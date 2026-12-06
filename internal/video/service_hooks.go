package video

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"
)

func (s *Service) VerifyHookSecret(secret string) bool {
	return s.active() && secret != "" && subtle.ConstantTimeCompare([]byte(secret), []byte(s.cfg.HookSecret)) == 1
}

// HookBody is the subset of ZLMediaKit hook fields the module reads.
type HookBody struct {
	MediaServerID string `json:"mediaServerId"`
	App           string `json:"app"`
	Stream        string `json:"stream"`
	Schema        string `json:"schema"`
	Params        string `json:"params"`
	IP            string `json:"ip"`
	ID            string `json:"id"`
}

// Hook handles one media server event and returns the JSON reply. Handlers are
// idempotent and never trust counts from hooks, so duplicated, delayed or
// reordered deliveries cannot corrupt viewer counts or task state.
func (s *Service) Hook(ctx context.Context, event string, body HookBody) map[string]any {
	ok := map[string]any{"code": 0, "msg": "success"}
	deny := func(msg string) map[string]any { return map[string]any{"code": -1, "msg": msg} }
	if body.MediaServerID != "" && body.MediaServerID != s.activeMediaID() {
		return deny("unknown media server")
	}
	params, _ := url.ParseQuery(body.Params)
	switch event {
	case "on_play":
		if s.playAllowed(ctx, body, params) {
			return ok
		}
		return deny("play not authorized")
	case "on_publish":
		// Only the module's own FFmpeg output (from loopback) and GB28181
		// streams the platform INVITEd may publish.
		allowed := body.App == appTranscode && loopback(body.IP) && s.mgr.validInternalToken(body.App, body.Stream, params.Get("vt"))
		if !allowed && s.gb != nil && (body.App == appSource || body.App == appTest) {
			allowed = s.gb.expects(body.App + "/" + body.Stream)
		}
		if allowed {
			return map[string]any{"code": 0, "msg": "success", "enable_hls": body.App != appTest, "enable_rtsp": true, "enable_rtmp": false, "enable_ts": false, "enable_fmp4": false, "enable_mp4": false, "enable_audio": true, "add_mute_audio": false, "auto_close": false}
		}
		return deny("publish not authorized")
	case "on_stream_none_reader":
		// The manager, not the reader count, decides when to release.
		s.triggerReap()
		return map[string]any{"code": 0, "close": false}
	case "on_stream_not_found":
		return map[string]any{"code": 0, "close": true}
	case "on_server_started":
		s.log.Info("media server started; marking media tasks for recovery")
		s.mgr.markAllLost()
		s.triggerReconcile()
		return ok
	case "on_server_keepalive":
		s.healthMu.Lock()
		s.keepaliveAt = s.now()
		s.healthMu.Unlock()
		return ok
	case "on_rtp_server_timeout":
		// A GB28181 device stopped sending; reconcile marks the task lost.
		s.triggerReconcile()
		return ok
	case "on_stream_changed":
		s.triggerReconcile()
		return ok
	}
	return ok
}

func (s *Service) playAllowed(ctx context.Context, body HookBody, params url.Values) bool {
	if enabled, _ := s.moduleEnabled(ctx); !enabled {
		return false
	}
	vt := params.Get("vt")
	// FFmpeg reading a source inside the media container.
	if loopback(body.IP) && s.mgr.validInternalToken(body.App, body.Stream, vt) {
		return true
	}
	// The API's WHEP request: "<sessionId>.<signal>".
	if id, sig, found := strings.Cut(vt, "."); found {
		sess, ok := s.mgr.session(id)
		return ok && subtle.ConstantTimeCompare([]byte(sig), []byte(s.signalToken(id))) == 1 && sess.App == body.App && sess.StreamKey == body.Stream
	}
	// HLS through the authenticating reverse proxy.
	sess, ok := s.mgr.sessionByToken(vt)
	return ok && sess.App == body.App && sess.StreamKey == body.Stream
}

// MediaAuth authorizes one HLS request forwarded by the reverse proxy
// (nginx auth_request or the Vite dev middleware). The path carries the play
// token: <prefix>/<token>/<app>/<stream>/<file>.
func (s *Service) MediaAuth(ctx context.Context, uri string) bool {
	if !s.active() {
		return false
	}
	u, err := url.Parse(uri)
	if err != nil {
		return false
	}
	rest, ok := strings.CutPrefix(u.Path, s.cfg.HLSPublicPath+"/")
	if !ok {
		return false
	}
	parts := strings.SplitN(rest, "/", 4)
	if len(parts) != 4 || strings.Contains(parts[3], "..") {
		return false
	}
	file := strings.ToLower(parts[3])
	if !strings.HasSuffix(file, ".m3u8") && !strings.HasSuffix(file, ".ts") && !strings.HasSuffix(file, ".m4s") && !strings.HasSuffix(file, ".mp4") {
		return false
	}
	if enabled, _ := s.moduleEnabled(ctx); !enabled {
		return false
	}
	sess, ok := s.mgr.sessionByToken(parts[0])
	return ok && sess.App == parts[1] && sess.StreamKey == parts[2]
}

func loopback(ip string) bool {
	addr, err := netip.ParseAddr(strings.Trim(ip, "[]"))
	if err != nil {
		parsed := net.ParseIP(ip)
		return parsed != nil && parsed.IsLoopback()
	}
	return addr.Unmap().IsLoopback()
}

// IsLimit reports resource-limit errors (HTTP 429).
func IsLimit(err error) bool {
	return errors.Is(err, errLimitSources) || errors.Is(err, errLimitTrans) || errors.Is(err, errLimitSession) || errors.Is(err, errBackoff)
}

// scrubbedError keeps the wrapped error for errors.Is while removing a secret
// from the message shown to users and written to logs.
type scrubbedError struct {
	msg string
	err error
}

func (e scrubbedError) Error() string { return e.msg }
func (e scrubbedError) Unwrap() error { return e.err }

func scrubSecret(err error, secret string) error {
	if err == nil || len(secret) < 3 || !strings.Contains(err.Error(), secret) {
		return err
	}
	return scrubbedError{msg: strings.ReplaceAll(err.Error(), secret, "***"), err: err}
}
