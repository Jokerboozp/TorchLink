package video

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"iot-platform/internal/model"
	"strings"
	"time"
)

// PlayRequest is the viewer's request. Browsers pick a variant and protocol
// only; stream IDs, source URLs and output profiles are decided server-side.
type PlayRequest struct {
	Stream   string     `json:"stream"`
	Protocol string     `json:"protocol"`
	Caps     clientCaps `json:"caps"`
}

// PlayGrant is returned to the browser. Token is the short-lived media
// credential for HLS; the WebRTC offer goes through the authenticated API.
type PlayGrant struct {
	SessionID        string   `json:"sessionId"`
	Token            string   `json:"token"`
	HLSURL           string   `json:"hlsUrl"`
	WHEPURL          string   `json:"whepUrl"`
	Protocol         string   `json:"protocol"`
	Stream           string   `json:"stream"`
	Streams          []string `json:"streams"`
	Profile          string   `json:"profile"`
	ProfileName      string   `json:"profileName"`
	Reason           string   `json:"reason,omitempty"`
	VideoCodec       string   `json:"videoCodec,omitempty"`
	AudioCodec       string   `json:"audioCodec,omitempty"`
	AudioNote        string   `json:"audioNote"`
	ExpiresAt        int64    `json:"expiresAt"`
	HeartbeatSeconds int      `json:"heartbeatSeconds"`
}

func (s *Service) ready(ctx context.Context) error {
	if !s.cfg.Deployed() {
		return ErrNotDeployed
	}
	if !s.active() {
		return ErrNotDeployed
	}
	enabled, err := s.moduleEnabled(ctx)
	if err != nil {
		return err
	}
	if !enabled {
		return ErrModuleDisabled
	}
	if !s.mediaHealthy() {
		return ErrMediaDown
	}
	return nil
}

// CameraAvailable tells whether a camera can currently be offered for live view.
func (s *Service) CameraAvailable(ctx context.Context, tenant, camera string) bool {
	if s.ready(ctx) != nil {
		return false
	}
	cfg, err := s.store.GetCameraLiveConfig(ctx, tenant, camera)
	return err == nil && cfg.Enabled && liveConfigured(cfg)
}

// CreateSession authorizes the viewer, starts or joins the media tasks and
// issues a play session.
func (s *Service) CreateSession(ctx context.Context, tenant string, viewer Viewer, cameraID string, req PlayRequest) (PlayGrant, error) {
	if err := s.ready(ctx); err != nil {
		return PlayGrant{}, err
	}
	camera, err := s.cameras(ctx, tenant, cameraID)
	if err != nil || !camera.Enabled {
		return PlayGrant{}, ErrNotConfigured
	}
	if err := s.authorize(ctx, tenant, viewer, camera); err != nil {
		return PlayGrant{}, ErrForbidden
	}
	cfg, err := s.store.GetCameraLiveConfig(ctx, tenant, cameraID)
	if err != nil || !cfg.Enabled || !liveConfigured(cfg) {
		return PlayGrant{}, ErrNotConfigured
	}
	variant := req.Stream
	if variant != "main" && variant != "sub" {
		variant = cfg.DefaultStream
	}
	protocol := req.Protocol
	if protocol != "hls" {
		protocol = "webrtc"
	}
	spec, variant, err := s.source(ctx, tenant, cameraID, cfg, variant)
	if err != nil {
		return PlayGrant{}, err
	}
	cred := spec.Cred
	source, err := s.mgr.ensureSource(ctx, tenant, cameraID, variant, spec)
	if err != nil {
		return PlayGrant{}, scrubSecret(fmt.Errorf("取流失败：%w", err), cred.Password)
	}
	info, _ := s.mgr.sourceInfo(ctx, tenant, cameraID, variant)
	videoTrack, _ := info.video()
	audioTrack, _ := info.audio()
	profileID, reason, err := chooseProfile(cfg.TranscodeMode, cfg.TranscodeProfile, videoTrack.Codec, cfg.SourceBFrames, protocol, req.Caps, s.transcodeCap)
	if err != nil {
		if errors.Is(err, errNeedsTranscode) {
			return PlayGrant{}, invalid("%s；请管理员开启转码或改用兼容码流", reason)
		}
		return PlayGrant{}, invalid("%v", err)
	}
	app, stream := appSource, source.stream
	profile, _ := findProfile(profileID)
	if profile.Transcode {
		out, err := s.mgr.ensureTranscode(ctx, source, profile)
		if err != nil {
			return PlayGrant{}, scrubSecret(fmt.Errorf("转码失败：%w", err), cred.Password)
		}
		app, stream = appTranscode, out.stream
	}
	if protocol == "hls" {
		s.waitHLS(ctx, app, stream)
	}
	now := s.now()
	maxExpiry := now.Add(12 * time.Hour)
	if !viewer.ExpiresAt.IsZero() && viewer.ExpiresAt.Before(maxExpiry) {
		maxExpiry = viewer.ExpiresAt
	}
	token := randomToken(32)
	sess := &liveSession{VideoPlaySession: model.VideoPlaySession{ID: "vps_" + randomToken(12), TenantID: tenant, CameraID: cameraID, Username: viewer.Username, ManagedUser: viewer.Managed, SessionVersion: viewer.SessionVersion, Stream: variant, Profile: profileID, App: app, StreamKey: stream, TokenHash: hashToken(token), CreatedAt: now.UnixMilli(), ExpiresAt: min(now.Add(s.cfg.LeaseTTL).UnixMilli(), maxExpiry.UnixMilli()), MaxExpiresAt: maxExpiry.UnixMilli()}}
	if err := s.mgr.addSession(sess); err != nil {
		return PlayGrant{}, err
	}
	if err := s.store.SaveVideoPlaySession(ctx, sess.VideoPlaySession); err != nil {
		s.log.Warn("persist video session failed", "session", sess.ID, "error", err)
	}
	streams := []string{"main"}
	if cfg.SubStreamURL != "" && cfg.AccessMode != accessGB {
		streams = append(streams, "sub")
	}
	audioCodec := audioTrack.Codec
	return PlayGrant{
		SessionID: sess.ID, Token: token,
		HLSURL:   fmt.Sprintf("%s/%s/%s/%s/hls.m3u8", s.cfg.HLSPublicPath, token, app, stream),
		WHEPURL:  "/api/v1/video/play-sessions/" + sess.ID + "/whep",
		Protocol: protocol, Stream: variant, Streams: streams, Profile: profileID, ProfileName: profile.Name, Reason: reason,
		VideoCodec: videoTrack.Codec, AudioCodec: audioCodec, AudioNote: audioNote(audioCodec, profileID, protocol),
		ExpiresAt: sess.ExpiresAt, HeartbeatSeconds: max(5, int(s.cfg.LeaseTTL.Seconds()/3)),
	}, nil
}

// source resolves where a camera variant comes from. RTSP targets are
// validated again at use time, since DNS may have changed since saving.
func (s *Service) source(ctx context.Context, tenant, camera string, cfg model.CameraLiveConfig, variant string) (sourceSpec, string, error) {
	if cfg.AccessMode == accessGB {
		return sourceSpec{GB: &gbTarget{Tenant: tenant, DeviceID: cfg.GBDeviceID, ChannelID: cfg.GBChannelID}}, "main", nil
	}
	cred, err := s.credentials(ctx, tenant, camera)
	if err != nil {
		return sourceSpec{}, variant, invalid("摄像头凭据不可用：%v", err)
	}
	raw := cfg.MainStreamURL
	if variant == "sub" && cfg.SubStreamURL != "" {
		raw = cfg.SubStreamURL
	} else {
		variant = "main"
	}
	pinned, err := s.guard.pinnedRTSP(ctx, raw)
	if err != nil {
		return sourceSpec{}, variant, invalid("摄像头地址未通过目标地址校验")
	}
	return sourceSpec{URL: pinned.String(), Cred: cred}, variant, nil
}

// waitHLS waits briefly for the first HLS segment so the player's first
// playlist request succeeds; the player still retries if it is not ready.
func (s *Service) waitHLS(ctx context.Context, app, stream string) {
	deadline := s.now().Add(8 * time.Second)
	for s.now().Before(deadline) {
		if ready, err := s.media.HLSReady(ctx, app, stream); err == nil && ready {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (s *Service) ownSession(tenant string, viewer Viewer, id string) (*liveSession, error) {
	if !s.active() {
		return nil, ErrNotDeployed
	}
	sess, ok := s.mgr.session(id)
	if !ok || sess.TenantID != tenant || sess.Username != viewer.Username || sess.ManagedUser != viewer.Managed {
		return nil, ErrSessionGone
	}
	return sess, nil
}

// signalToken lets the media server's on_play hook recognize the API's own
// WHEP request for one session without exposing the browser's HLS token.
func (s *Service) signalToken(sessionID string) string {
	mac := hmac.New(sha256.New, []byte(s.cfg.HookSecret))
	mac.Write([]byte("whep\x00" + sessionID))
	return hex.EncodeToString(mac.Sum(nil))[:40]
}

// WHEP forwards the SDP offer of an authorized session.
func (s *Service) WHEP(ctx context.Context, tenant string, viewer Viewer, id, offer string) (string, error) {
	sess, err := s.ownSession(tenant, viewer, id)
	if err != nil {
		return "", err
	}
	if err := s.ready(ctx); err != nil {
		return "", err
	}
	if len(offer) == 0 || len(offer) > 64<<10 || !strings.HasPrefix(strings.TrimSpace(offer), "v=0") {
		return "", invalid("SDP offer 无效")
	}
	answer, del, err := s.media.WHEP(ctx, sess.App, sess.StreamKey, sess.ID+"."+s.signalToken(sess.ID), offer)
	if err != nil {
		return "", err
	}
	s.mgr.addWHEP(id, del)
	return answer, nil
}

// HeartbeatResult is returned on each lease renewal.
type HeartbeatResult struct {
	ExpiresAt  int64  `json:"expiresAt"`
	MediaState string `json:"mediaState"`
	Message    string `json:"message,omitempty"`
}

// Heartbeat re-validates the viewer and renews the lease. When the media task
// was lost (media server restart, camera reconnect give-up), it is restarted
// with bounded backoff and the player is told to reconnect.
func (s *Service) Heartbeat(ctx context.Context, tenant string, viewer Viewer, id string, rendering bool) (HeartbeatResult, error) {
	sess, err := s.ownSession(tenant, viewer, id)
	if err != nil {
		return HeartbeatResult{}, err
	}
	if err := s.ready(ctx); err != nil {
		if errors.Is(err, ErrModuleDisabled) {
			s.mgr.revoke(id, "module disabled")
		}
		return HeartbeatResult{}, err
	}
	if err := s.recheck(ctx, sess.VideoPlaySession); err != nil {
		s.mgr.revoke(id, "access revoked")
		return HeartbeatResult{}, ErrForbidden
	}
	renewed, firstRender, err := s.mgr.renew(id, rendering)
	if err != nil {
		return HeartbeatResult{}, ErrSessionGone
	}
	if firstRender {
		if cfg, err := s.store.GetCameraLiveConfig(ctx, tenant, sess.CameraID); err == nil {
			cfg.LastPlayableAt = s.now().UnixMilli()
			_ = s.store.SaveCameraLiveConfig(ctx, cfg)
		}
	}
	out := HeartbeatResult{ExpiresAt: renewed.ExpiresAt, MediaState: "running"}
	state, lastErr := s.mgr.taskState(sess.App, sess.StreamKey)
	if state != taskRunning {
		if err := s.restart(ctx, sess.VideoPlaySession); err != nil {
			out.MediaState, out.Message = "reconnecting", redactText(err.Error())
		} else {
			out.MediaState = "restarted"
		}
		if lastErr != "" && out.Message == "" {
			out.Message = lastErr
		}
	}
	return out, nil
}

func (s *Service) restart(ctx context.Context, sess model.VideoPlaySession) error {
	cfg, err := s.store.GetCameraLiveConfig(ctx, sess.TenantID, sess.CameraID)
	if err != nil || !cfg.Enabled || !liveConfigured(cfg) {
		return ErrNotConfigured
	}
	spec, _, err := s.source(ctx, sess.TenantID, sess.CameraID, cfg, sess.Stream)
	if err != nil {
		return err
	}
	source, err := s.mgr.ensureSource(ctx, sess.TenantID, sess.CameraID, sess.Stream, spec)
	if err != nil {
		return scrubSecret(err, spec.Cred.Password)
	}
	if sess.App == appTranscode {
		profile, _ := findProfile(sess.Profile)
		if _, err := s.mgr.ensureTranscode(ctx, source, profile); err != nil {
			return err
		}
	}
	s.mgr.mu.Lock()
	if t := s.mgr.tasks[sess.App+"/"+sess.StreamKey]; t != nil {
		t.viewers[sess.ID] = true
		t.zeroSince = time.Time{}
	}
	s.mgr.mu.Unlock()
	return nil
}

// Stop ends a session on the viewer's request (closing the dialog).
func (s *Service) Stop(tenant string, viewer Viewer, id string) error {
	if _, err := s.ownSession(tenant, viewer, id); err != nil {
		return err
	}
	s.mgr.revoke(id, "stopped by viewer")
	return nil
}

// CameraChanged ends live playback of a camera after its metadata changed in
// a way that affects authorization (device link, disabled) or it was deleted.
func (s *Service) CameraChanged(tenant, camera, reason string) {
	if s.active() {
		s.mgr.stopCamera(tenant, camera, reason)
	}
}

// RevalidateTenant re-checks the tenant's sessions now, after users, roles or
// device scopes changed, instead of waiting for the next sweep.
func (s *Service) RevalidateTenant(ctx context.Context, tenant string) {
	if !s.active() {
		return
	}
	for _, sess := range s.mgr.activeSessions() {
		if sess.TenantID != tenant {
			continue
		}
		if err := s.recheck(ctx, sess); err != nil {
			s.mgr.revoke(sess.ID, "access revoked")
		}
	}
}

// ---- media server hooks ----

// VerifyHookSecret checks the shared secret carried in the hook URL.
