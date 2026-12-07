// Package video implements the optional camera live module: per-camera live
// configuration, connection tests, play sessions and the lifecycle of media
// tasks on an independent media server (ZLMediaKit). Basic camera metadata
// and alarm linkage never depend on this package being deployed or healthy.
package video

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"iot-platform/internal/config"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
	"iot-platform/internal/video/gb28181"
)

// Module states reported to the UI.
const (
	StateNotDeployed   = "not_deployed"
	StateMisconfigured = "misconfigured"
	StateDisabled      = "disabled"
	StateEnabled       = "enabled"
	StateDegraded      = "degraded"
)

// Errors with a stable meaning for HTTP mapping.
var (
	ErrNotDeployed    = errors.New("直播模块未部署")
	ErrModuleDisabled = errors.New("直播功能未启用")
	ErrMediaDown      = errors.New("媒体服务暂不可用，请稍后重试")
	ErrNotConfigured  = errors.New("该摄像头未配置或未启用直播")
	ErrForbidden      = errors.New("无权观看该摄像头直播")
	ErrSessionGone    = errors.New("播放会话已结束")
)

// Viewer is the authenticated user asking to watch.
type Viewer struct {
	Username       string
	Managed        bool
	SessionVersion int64
	ExpiresAt      time.Time
}

// CameraLookup reads basic camera metadata without request scoping.
type CameraLookup func(ctx context.Context, tenant, camera string) (model.VideoCameraMapping, error)

// Authorizer re-checks, at any time, that a viewer may still watch a camera:
// the account is enabled, its session is valid, it holds the watch permission
// and the camera's device is in its device scope.
type Authorizer func(ctx context.Context, tenant string, viewer Viewer, camera model.VideoCameraMapping) error

type Service struct {
	cfg       config.VideoConfig
	store     ports.VideoStore
	cameras   CameraLookup
	authorize Authorizer
	media     mediaServer
	failover  *failoverMedia
	mgr       *manager
	gb        *gbGateway
	guard     targetGuard
	seal      sealer
	log       *slog.Logger

	healthMu       sync.Mutex
	healthy        bool
	healthErr      string
	healthAt       time.Time
	keepaliveAt    time.Time
	moduleCacheMu  sync.RWMutex
	moduleCacheVal bool
	moduleCacheAt  time.Time
	testMu         sync.Mutex
	testResults    map[string]testMemo
	reconcileCh    chan struct{}
	reapCh         chan struct{}
	now            func() time.Time
	stopMu         sync.Mutex
	closed         bool
	cancel         context.CancelFunc
	wg             sync.WaitGroup
	started        atomic.Bool
	transcodeCap   bool
}

type testMemo struct {
	fingerprint string
	result      model.CameraLiveTest
}

// New builds the service. It is always safe to call; when the media server is
// not deployed every live operation reports ErrNotDeployed.
func New(cfg config.VideoConfig, store ports.VideoStore, cameras CameraLookup, authorize Authorizer, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	s := &Service{
		cfg:         cfg,
		store:       store,
		cameras:     cameras,
		authorize:   authorize,
		log:         log,
		testResults: map[string]testMemo{},
		reconcileCh: make(chan struct{}, 1),
		reapCh:      make(chan struct{}, 1),
		now:         time.Now,
	}
	s.guard = targetGuard{networks: cfg.AllowedCIDRs, denied: cfg.DeniedCIDRs, ports: cfg.AllowedPorts}
	s.seal = sealer{key: cfg.CredentialKey, keyID: cfg.CredentialKeyID}
	if cfg.Deployed() && cfg.Problem() == nil && store != nil {
		s.media = newZLM(cfg.MediaAPIURL, cfg.MediaSecret)
		if len(cfg.Standbys) > 0 {
			members := []mediaMember{{id: cfg.MediaServerID, mediaIP: cfg.GB28181.MediaIP, server: s.media}}
			for _, standby := range cfg.Standbys {
				members = append(members, mediaMember{id: standby.ID, mediaIP: standby.MediaIP, server: newZLM(standby.URL, cfg.MediaSecret)})
			}
			s.failover = newFailoverMedia(members)
			s.failover.onSwitch = s.mediaSwitched
			s.media = s.failover
		}
		s.transcodeCap = cfg.Transcode
		s.mgr = newManager(managerConfig{HookSecret: cfg.HookSecret, LeaseTTL: cfg.LeaseTTL, IdleGrace: cfg.IdleGrace, StartTimeout: cfg.StartTimeout, MaxSessions: cfg.MaxSessions, MaxSources: cfg.MaxSourceStreams, MaxTranscodes: cfg.MaxTranscodes}, s.media, store, log)
		s.newGB()
	}
	return s
}

// newGB prepares the GB28181 SIP server. A configuration problem only
// disables GB28181 access; RTSP and ONVIF cameras are unaffected.
func (s *Service) newGB() {
	c := s.cfg.GB28181
	if !c.Enabled || c.Problem() != nil {
		return
	}
	g := &gbGateway{cfg: c, store: s.store, seal: s.seal, guard: s.guard, media: s.media, failover: s.failover, log: s.log, now: func() time.Time { return s.now() }, calls: map[string]gbCall{}, pending: map[string]bool{}, catalogs: map[string]*catalogBuffer{}}
	mac := hmac.New(sha256.New, []byte(s.cfg.HookSecret))
	mac.Write([]byte("gb28181-nonce-key"))
	srv, err := gb28181.New(gb28181.Config{ServerID: c.ServerID, Domain: c.Domain, Listen: c.Listen, SIPHost: c.SIPHost, SIPPort: c.SIPPort, NonceKey: mac.Sum(nil), Log: s.log}, g)
	if err != nil {
		s.log.Warn("GB28181 server not created", "error", err)
		return
	}
	g.sip = srv
	g.onLost = func(app, stream string) { s.mgr.markLost(app, stream, "国标设备已停止发送视频") }
	s.gb, s.mgr.gb = g, g
}

func (s *Service) active() bool { return s.mgr != nil }

// Start runs background maintenance. Failures only degrade the module.
func (s *Service) Start(ctx context.Context) {
	if !s.active() || !s.started.CompareAndSwap(false, true) {
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	s.stopMu.Lock()
	if s.closed {
		s.stopMu.Unlock()
		cancel()
		return
	}
	s.cancel = cancel
	s.stopMu.Unlock()
	if s.gb != nil {
		err := s.gb.sip.Start(loopCtx)
		s.gb.mu.Lock()
		s.gb.running = err == nil
		if err != nil {
			s.gb.startErr = "SIP 端口监听失败，请检查端口占用：" + err.Error()
			s.log.Warn("GB28181 SIP server failed to start", "error", err)
		}
		s.gb.mu.Unlock()
	}
	if err := s.mgr.restore(loopCtx); err != nil {
		s.log.Warn("restore video sessions failed", "error", err)
	}
	s.checkHealth(loopCtx)
	s.stopMu.Lock()
	if s.closed {
		s.stopMu.Unlock()
		return
	}
	s.wg.Add(1)
	s.stopMu.Unlock()
	go func() {
		defer s.wg.Done()
		s.loop(loopCtx)
	}()
}

// Close synchronously stops background maintenance and closes the GB28181 SIP
// server so ports are freed before leadership handover or shutdown completes.
func (s *Service) Close() {
	if s == nil {
		return
	}
	s.stopMu.Lock()
	s.closed = true
	cancel := s.cancel
	s.cancel = nil
	s.stopMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if s.gb != nil && s.gb.sip != nil {
		s.gb.mu.Lock()
		s.gb.running = false
		s.gb.mu.Unlock()
		s.gb.sip.Close()
	}
	s.wg.Wait()
}

func (s *Service) loop(ctx context.Context) {
	reap := time.NewTicker(5 * time.Second)
	sweep := time.NewTicker(15 * time.Second)
	reconcile := time.NewTicker(30 * time.Second)
	prune := time.NewTicker(time.Hour)
	defer reap.Stop()
	defer sweep.Stop()
	defer reconcile.Stop()
	defer prune.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-reap.C:
			s.mgr.reap()
		case <-s.reapCh:
			s.mgr.reap()
		case <-sweep.C:
			s.checkHealth(ctx)
			s.sweep(ctx)
		case <-reconcile.C:
			s.reconcile(ctx)
		case <-s.reconcileCh:
			s.reconcile(ctx)
		case <-prune.C:
			_ = s.store.PruneVideoPlaySessions(ctx, s.now().Add(-24*time.Hour).UnixMilli())
		}
	}
}

func (s *Service) triggerReconcile() {
	if s.reconcileCh == nil {
		return
	}
	select {
	case s.reconcileCh <- struct{}{}:
	default:
	}
}

func (s *Service) triggerReap() {
	if s.reapCh == nil {
		return
	}
	select {
	case s.reapCh <- struct{}{}:
	default:
	}
}

func (s *Service) reconcile(ctx context.Context) {
	if !s.mediaHealthy() {
		return
	}
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := s.mgr.reconcile(c); err != nil {
		s.log.Warn("video reconcile failed", "error", redactText(err.Error()))
	}
}

func (s *Service) checkHealth(ctx context.Context) {
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	err := s.media.Health(c)
	cancel()
	s.healthMu.Lock()
	was := s.healthy
	s.healthy, s.healthAt = err == nil, s.now()
	s.healthErr = ""
	if err != nil {
		s.healthErr = err.Error()
	}
	s.healthMu.Unlock()
	if err == nil && !was {
		// Recovered (or first seen): reconcile to adopt or clean up.
		s.triggerReconcile()
	}
}

// activeMediaID is the server ID whose hooks are accepted: the active media
// server. Hooks of a standby, such as its start-up event, are ignored.
func (s *Service) activeMediaID() string {
	if s.failover != nil {
		return s.failover.current().id
	}
	return s.cfg.MediaServerID
}

// mediaSwitched moves the module to another media server: streams of the
// previous server are lost, so tasks are marked for recovery and restarted
// on the new server; viewers reconnect as after a media server restart.
func (s *Service) mediaSwitched(from, to mediaMember) {
	s.log.Warn("media server failover", "from", from.id, "to", to.id)
	s.mgr.markAllLost()
	s.triggerReconcile()
}

func (s *Service) mediaHealthy() bool {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	return s.healthy
}

// sweep re-validates every live session so permission changes, disabled
// users, removed device scope or disabled cameras stop playback within one
// sweep even if the browser keeps a WebRTC connection open.
func (s *Service) sweep(ctx context.Context) {
	enabled, _ := s.moduleEnabled(ctx)
	for _, sess := range s.mgr.activeSessions() {
		if !enabled {
			s.mgr.revoke(sess.ID, "module disabled")
			continue
		}
		if err := s.recheck(ctx, sess); err != nil {
			s.log.Info("video session revoked", "session", sess.ID, "reason", err.Error())
			s.mgr.revoke(sess.ID, "access revoked")
		}
	}
}

func (s *Service) recheck(ctx context.Context, sess model.VideoPlaySession) error {
	camera, err := s.cameras(ctx, sess.TenantID, sess.CameraID)
	if err != nil || !camera.Enabled {
		return ErrNotConfigured
	}
	cfg, err := s.store.GetCameraLiveConfig(ctx, sess.TenantID, sess.CameraID)
	if err != nil || !cfg.Enabled {
		return ErrNotConfigured
	}
	viewer := Viewer{Username: sess.Username, Managed: sess.ManagedUser, SessionVersion: sess.SessionVersion, ExpiresAt: time.UnixMilli(sess.MaxExpiresAt)}
	return s.authorize(ctx, sess.TenantID, viewer, camera)
}

const videoModuleStateTTL = 2 * time.Second

func (s *Service) moduleEnabled(ctx context.Context) (bool, error) {
	if s.store == nil {
		return false, nil
	}
	now := s.now()
	s.moduleCacheMu.RLock()
	if !s.moduleCacheAt.IsZero() && now.Sub(s.moduleCacheAt) < videoModuleStateTTL {
		val := s.moduleCacheVal
		s.moduleCacheMu.RUnlock()
		return val, nil
	}
	s.moduleCacheMu.RUnlock()
	state, err := s.store.GetVideoModuleState(ctx)
	if err == nil {
		s.moduleCacheMu.Lock()
		s.moduleCacheVal = state.Enabled
		s.moduleCacheAt = now
		s.moduleCacheMu.Unlock()
	}
	return state.Enabled, err
}

// Status describes the module for the UI.
type Status struct {
	State        string `json:"state"`
	Deployed     bool   `json:"deployed"`
	Enabled      bool   `json:"enabled"`
	MediaHealthy bool   `json:"mediaHealthy"`
	// ActiveMediaServer names the media server in use when standbys exist.
	ActiveMediaServer  string           `json:"activeMediaServer,omitempty"`
	Message            string           `json:"message"`
	TranscodeAvailable bool             `json:"transcodeAvailable"`
	UpdatedBy          string           `json:"updatedBy,omitempty"`
	UpdatedAt          int64            `json:"updatedAt,omitempty"`
	Brands             []map[string]any `json:"brands,omitempty"`
	Profiles           []outputProfile  `json:"profiles,omitempty"`
	ActiveSessions     int              `json:"activeSessions"`
	ActiveSources      int              `json:"activeSources"`
	ActiveTranscodes   int              `json:"activeTranscodes"`
	MaxTranscodes      int              `json:"maxTranscodes,omitempty"`
	HeartbeatSeconds   int              `json:"heartbeatSeconds,omitempty"`
	GB28181            *GBStatus        `json:"gb28181,omitempty"`
}

func (s *Service) Status(ctx context.Context) Status {
	st := Status{State: StateNotDeployed, Message: "直播模块未部署；摄像头资料与设备关联不受影响。", Brands: BrandTemplates(), Profiles: OutputProfiles()}
	if !s.cfg.Deployed() {
		return st
	}
	st.Deployed = true
	st.GB28181 = s.gbStatus()
	if problem := s.cfg.Problem(); problem != nil || s.store == nil {
		st.State, st.Message = StateMisconfigured, "直播模块部署配置无效，请检查 IOT_VIDEO_* 配置。"
		return st
	}
	module, err := s.store.GetVideoModuleState(ctx)
	st.Enabled, st.UpdatedBy, st.UpdatedAt = module.Enabled, module.UpdatedBy, module.UpdatedAt
	st.MediaHealthy = s.mediaHealthy()
	if s.failover != nil {
		st.ActiveMediaServer = s.failover.current().id
	}
	st.TranscodeAvailable = s.transcodeCap
	st.MaxTranscodes = s.cfg.MaxTranscodes
	st.HeartbeatSeconds = max(5, int(s.cfg.LeaseTTL.Seconds()/3))
	st.ActiveSessions, st.ActiveSources, st.ActiveTranscodes = s.mgr.counts()
	switch {
	case err != nil:
		st.State, st.Message = StateDegraded, "读取直播开关失败"
	case !module.Enabled:
		st.State, st.Message = StateDisabled, "直播模块已部署但未启用。"
	case !st.MediaHealthy:
		st.State, st.Message = StateDegraded, "直播已启用，但媒体服务不可用；摄像头资料管理不受影响。"
	default:
		st.State, st.Message = StateEnabled, "直播已启用，媒体服务运行正常。"
	}
	return st
}

// SetModule switches the business switch. Turning it off revokes every
// session and removes every pull and transcode task; stored configuration is
// kept. The media container itself keeps running until the deployment stops it.
func (s *Service) SetModule(ctx context.Context, enabled bool, actor string) error {
	if !s.active() {
		return ErrNotDeployed
	}
	if err := s.store.SaveVideoModuleState(ctx, model.VideoModuleState{Enabled: enabled, UpdatedBy: actor, UpdatedAt: s.now().UnixMilli()}); err != nil {
		return err
	}
	s.moduleCacheMu.Lock()
	s.moduleCacheVal = enabled
	s.moduleCacheAt = s.now()
	s.moduleCacheMu.Unlock()
	if !enabled {
		s.mgr.stopAll("module disabled")
	}
	return nil
}

// LiveConfigInput is the administrator's form. Password is write-only: empty
