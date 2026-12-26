package cameras

import (
	"cmp"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"iot-platform/internal/cameras/gb28181"
	"iot-platform/internal/config"
	"iot-platform/internal/netguard"
	"iot-platform/internal/plugin"
)

const (
	appGB28181 = "rtp"
	appProxy   = "live"
)

// Service orchestrates camera inventory, GB/T 28181 SIP signaling, ZLMediaKit
// streaming, alarm linkage matching, and snapshot retrieval.
type Service struct {
	cfg    config.CameraConfig
	store  Store
	cipher *Cipher
	tokens *playTokenSigner
	zlm    *ZLMClient
	gb     *gb28181.Server
	policy netguard.Policy
	log    *slog.Logger

	mu            sync.Mutex
	proxyKeys     map[string]string // "app/stream" -> zlm proxy key
	gbStreams     map[string]bool   // streamID -> active
	activeClips   map[string]int    // "app/stream" -> active clip recordings count
	startGroup    singleflight.Group
	rtcSynced     atomic.Bool
	mp4PathSynced atomic.Bool
}

func NewService(cfg config.CameraConfig, jwtSecret string, store Store, log *slog.Logger) (*Service, error) {
	if log == nil {
		log = slog.Default()
	}
	cph, err := NewCipher(jwtSecret)
	if err != nil {
		return nil, err
	}
	allowed := make([]netip.Prefix, 0, len(cfg.AllowedCIDRs))
	for _, cidr := range cfg.AllowedCIDRs {
		if cidr == nil {
			continue
		}
		if p, err := netip.ParsePrefix(cidr.String()); err == nil {
			allowed = append(allowed, p)
		}
	}
	svc := &Service{
		cfg:         cfg,
		store:       store,
		cipher:      cph,
		tokens:      newPlayTokenSigner(jwtSecret),
		zlm:         NewZLMClient(cfg.ZLMURL, cfg.ZLMSecret),
		policy:      netguard.Policy{Allowed: allowed},
		log:         log,
		proxyKeys:   map[string]string{},
		gbStreams:   map[string]bool{},
		activeClips: map[string]int{},
	}
	if cfg.GB28181Configured() {
		gbSrv, err := gb28181.NewServer(gb28181.Config{
			SIPID:           cfg.SIPID,
			SIPDomain:       cfg.SIPDomain,
			SIPHost:         cfg.SIPHost,
			SIPPort:         cfg.SIPPort,
			DefaultPassword: cfg.SIPPassword,
		}, gb28181.Callbacks{
			LookupDevice: svc.lookupGBDeviceForSIP,
			OnRegister:   svc.onGBRegister,
			OnHeartbeat:  svc.onGBHeartbeat,
			OnCatalog:    svc.onGBCatalog,
		}, log)
		if err != nil {
			log.Warn("gb28181 sip server disabled due to init error", "error", err)
		} else {
			svc.gb = gbSrv
		}
	}
	return svc, nil
}

// Start launches the optional GB/T 28181 SIP server and syncs rtc.externIP to ZLMediaKit.
func (s *Service) Start(ctx context.Context) {
	if s.gb != nil {
		s.gb.Start(ctx)
	}
	if s.MediaConfigured() && s.cfg.ZLMWebRTCHost != "" {
		go s.syncZLMWebRTCHost(ctx)
	}
}

func (s *Service) syncZLMWebRTCHost(ctx context.Context) {
	if s.cfg.ZLMWebRTCHost == "" || s.rtcSynced.Load() || !s.MediaConfigured() {
		return
	}
	if err := s.zlm.SetServerConfig(ctx, map[string]string{"rtc.externIP": s.cfg.ZLMWebRTCHost}); err != nil {
		s.log.Warn("sync zlm rtc.externIP failed (will retry on first playback)", "externIP", s.cfg.ZLMWebRTCHost, "error", err)
		return
	}
	s.rtcSynced.Store(true)
	s.log.Info("synced zlm rtc.externIP", "externIP", s.cfg.ZLMWebRTCHost)
}

// Close gracefully sends SIP BYE for all active streams and closes SIP sockets.
func (s *Service) Close() {
	if s.gb != nil {
		s.gb.Close()
	}
}

// ModulePlugin returns the ModulePlugin + JobRegistrar wrapper for plugin.Registry.
func (s *Service) ModulePlugin() plugin.ModulePlugin {
	return &cameraModulePlugin{svc: s}
}

type cameraModulePlugin struct{ svc *Service }

func (p *cameraModulePlugin) ID() string        { return "cameras" }
func (p *cameraModulePlugin) Name() string      { return "视频监控与国标接入" }
func (p *cameraModulePlugin) MenuIDs() []string { return []string{"cameras"} }

func (p *cameraModulePlugin) RegisterJobs(runner plugin.JobRunner) {
	if p.svc == nil || p.svc.store == nil {
		return
	}
	runner.RunSingleton("gb28181-offline-scan", 30*time.Second, func(ctx context.Context) error {
		return p.svc.MarkExpiredGBDevicesOffline(ctx)
	})
}

func (s *Service) MediaConfigured() bool   { return s.zlm != nil && s.zlm.Configured() }
func (s *Service) GB28181Configured() bool { return s.gb != nil }
func (s *Service) Config() config.CameraConfig {
	return s.cfg
}
func (s *Service) ZLM() *ZLMClient { return s.zlm }

// VerifyWebhookSecret checks the shared secret sent by ZLMediaKit webhook callbacks.
// Fails closed when IOT_ZLM_SECRET is unset.
func (s *Service) VerifyWebhookSecret(got string) bool {
	want := strings.TrimSpace(s.cfg.ZLMSecret)
	if want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(want)) == 1
}

// VerifyPlayToken parses and validates a short-lived playback JWT.
func (s *Service) VerifyPlayToken(token string) (PlayTokenClaims, error) {
	return s.tokens.Verify(token)
}

// ValidatePullURL checks scheme and SSRF allowlist for RTSP/RTMP/HLS/FLV URLs.
func (s *Service) ValidatePullURL(accessType, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Invalid("流地址不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return Invalid("流地址格式无效")
	}
	scheme := strings.ToLower(u.Scheme)
	switch accessType {
	case AccessTypeRTSP:
		if scheme != "rtsp" && scheme != "rtsps" {
			return Invalid("RTSP 摄像头流地址必须以 rtsp:// 或 rtsps:// 开头")
		}
	case AccessTypeRTMP:
		if scheme != "rtmp" && scheme != "rtmps" {
			return Invalid("RTMP 摄像头流地址必须以 rtmp:// 或 rtmps:// 开头")
		}
	case AccessTypeHLS, AccessTypeFLV:
		if scheme != "http" && scheme != "https" {
			return Invalid("HLS/FLV 流地址必须以 http:// 或 https:// 开头")
		}
	default:
		return Invalid("不支持的流协议类型")
	}
	host := u.Hostname()
	if host == "" {
		return Invalid("流地址缺少主机地址")
	}
	if s.cfg.ZLMURL != "" {
		if zu, err := url.Parse(s.cfg.ZLMURL); err == nil && strings.EqualFold(zu.Hostname(), host) {
			return Invalid("流地址不能指向平台流媒体网关自身")
		}
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if !s.policy.AllowedAddr(addr) {
			return Invalid(fmt.Sprintf("%s：%s", netguard.ErrDenied.Error(), host))
		}
		return nil
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".local") {
		return Invalid(fmt.Sprintf("%s：%s", netguard.ErrDenied.Error(), host))
	}
	// Resolve hostname to verify every target IP against IOT_CAMERA_ALLOWED_CIDRS (fail-closed).
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return Invalid(fmt.Sprintf("无法解析流地址主机名 %q，请填写允许网段内的 IP 或可解析域名", host))
	}
	for _, ip := range ips {
		if addr, ok := netip.AddrFromSlice(ip); ok {
			if !s.policy.AllowedAddr(addr) {
				return Invalid(fmt.Sprintf("%s：%s (%s)", netguard.ErrDenied.Error(), host, addr.String()))
			}
		}
	}
	return nil
}

// --- GB/T 28181 SIP callbacks ---

func (s *Service) lookupGBDeviceForSIP(ctx context.Context, gbDeviceID string) (gb28181.DeviceAuth, error) {
	dev, err := s.store.FindGBDeviceByCode(ctx, gbDeviceID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return gb28181.DeviceAuth{Allowed: false}, nil
		}
		return gb28181.DeviceAuth{}, err
	}
	if !dev.Enabled {
		return gb28181.DeviceAuth{Allowed: false}, nil
	}
	pass, err := s.cipher.Open(dev.TenantID, dev.ID, dev.PasswordEnc)
	if err != nil {
		return gb28181.DeviceAuth{}, err
	}
	return gb28181.DeviceAuth{Allowed: true, Password: pass}, nil
}

func (s *Service) onGBRegister(ctx context.Context, gbDeviceID, remoteIP string, remotePort int, online bool) {
	dev, err := s.store.FindGBDeviceByCode(ctx, gbDeviceID)
	if err != nil {
		return
	}
	status := StatusOffline
	if online {
		status = StatusOnline
	}
	now := time.Now().UnixMilli()
	if err := s.store.UpdateGBDeviceRuntime(ctx, dev.ID, remoteIP, remotePort, status, now); err != nil {
		s.log.Warn("update gb device register runtime failed", "gbDeviceId", gbDeviceID, "error", err)
		return
	}
	if !online {
		_ = s.store.UpdateGBDeviceCamerasStatus(ctx, gbDeviceID, StatusOffline, now)
	}
}

func (s *Service) onGBHeartbeat(ctx context.Context, gbDeviceID, remoteIP string, remotePort int) {
	dev, err := s.store.FindGBDeviceByCode(ctx, gbDeviceID)
	if err != nil || !dev.Enabled || dev.RemoteIP == "" || remoteIP != dev.RemoteIP {
		return
	}
	now := time.Now().UnixMilli()
	_ = s.store.UpdateGBDeviceRuntime(ctx, dev.ID, remoteIP, remotePort, StatusOnline, now)
}

func (s *Service) onGBCatalog(ctx context.Context, gbDeviceID, remoteIP string, channels []gb28181.CatalogChannel) {
	dev, err := s.store.FindGBDeviceByCode(ctx, gbDeviceID)
	if err != nil || !dev.Enabled || dev.Status != StatusOnline || dev.RemoteIP == "" || remoteIP != dev.RemoteIP {
		return
	}
	now := time.Now().UnixMilli()
	for _, ch := range channels {
		if ch.DeviceID == "" {
			continue
		}
		// Skip parent NVR record when multiple child channels are present.
		if len(channels) > 1 && ch.DeviceID == gbDeviceID && ch.Parental == "1" {
			continue
		}
		name := ch.Name
		if name == "" {
			name = fmt.Sprintf("%s-%s", dev.Name, ch.DeviceID)
		}
		status := StatusOnline
		if strings.EqualFold(ch.Status, "OFF") || strings.EqualFold(ch.Status, "OFFLINE") {
			status = StatusOffline
		}
		cam := Camera{
			ID:            NewID("cam"),
			TenantID:      dev.TenantID,
			Name:          name,
			Code:          ch.DeviceID,
			AccessType:    AccessTypeGB28181,
			GBDeviceID:    dev.GBDeviceID,
			GBChannelID:   ch.DeviceID,
			Vendor:        cmp.Or(ch.Manufacturer, dev.Vendor),
			SiteID:        dev.SiteID,
			BuildingID:    dev.BuildingID,
			Status:        status,
			LastCheckedAt: now,
			Enabled:       true,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		if _, err := s.store.UpsertGBChannel(ctx, cam); err != nil {
			s.log.Warn("upsert gb catalog channel failed", "gbDeviceId", gbDeviceID, "channelId", ch.DeviceID, "error", err)
		}
	}
}

func (s *Service) MarkExpiredGBDevicesOffline(ctx context.Context) error {
	expiry := s.cfg.HeartbeatExpiry
	if expiry <= 0 {
		expiry = 180
	}
	cutoff := time.Now().Add(-time.Duration(expiry) * time.Second).UnixMilli()
	expiredCodes, err := s.store.MarkExpiredGBDevicesOffline(ctx, cutoff)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	for _, code := range expiredCodes {
		_ = s.store.UpdateGBDeviceCamerasStatus(ctx, code, StatusOffline, now)
	}
	return nil
}

// --- GBDevice CRUD ---

func (s *Service) ListGBDevices(ctx context.Context, tenantID string) ([]GBDevice, error) {
	items, err := s.store.ListGBDevices(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].HasPassword = items[i].PasswordEnc != ""
		items[i].PasswordEnc = ""
	}
	return items, nil
}

type SaveGBDeviceInput struct {
	ID         string `json:"id"`
	GBDeviceID string `json:"gbDeviceId"`
	Name       string `json:"name"`
	Vendor     string `json:"vendor"`
	Transport  string `json:"transport"`
	Password   string `json:"password"`
	SiteID     string `json:"siteId"`
	BuildingID string `json:"buildingId"`
	Enabled    *bool  `json:"enabled"`
}

func (s *Service) SaveGBDevice(ctx context.Context, tenantID string, in SaveGBDeviceInput) (GBDevice, error) {
	in.GBDeviceID = strings.TrimSpace(in.GBDeviceID)
	in.Name = strings.TrimSpace(in.Name)
	if !ValidGBCode(in.GBDeviceID) {
		return GBDevice{}, Invalid("国标设备编号须为 10~20 位数字")
	}
	if in.Name == "" {
		return GBDevice{}, Invalid("设备名称不能为空")
	}
	transport := strings.TrimSpace(in.Transport)
	if transport == "" {
		transport = TransportTCPPassive
	}
	if transport != TransportTCPPassive && transport != TransportUDP {
		return GBDevice{}, Invalid("传输模式仅支持 tcp_passive 或 udp")
	}
	now := time.Now().UnixMilli()
	var existing GBDevice
	var err error
	if in.ID != "" {
		existing, err = s.store.GetGBDevice(ctx, tenantID, in.ID)
		if err != nil {
			return GBDevice{}, err
		}
	} else {
		existing = GBDevice{
			ID:        NewID("gbd"),
			TenantID:  tenantID,
			Status:    StatusOffline,
			Enabled:   true,
			CreatedAt: now,
		}
	}
	existing.GBDeviceID = in.GBDeviceID
	existing.Name = in.Name
	existing.Vendor = strings.TrimSpace(in.Vendor)
	existing.Transport = transport
	existing.SiteID = strings.TrimSpace(in.SiteID)
	existing.BuildingID = strings.TrimSpace(in.BuildingID)
	if in.Enabled != nil {
		existing.Enabled = *in.Enabled
	}
	if strings.TrimSpace(in.Password) != "" {
		sealed, err := s.cipher.Seal(tenantID, existing.ID, strings.TrimSpace(in.Password))
		if err != nil {
			return GBDevice{}, err
		}
		existing.PasswordEnc = sealed
	}
	existing.UpdatedAt = now

	saved, err := s.store.SaveGBDevice(ctx, existing)
	if err != nil {
		return GBDevice{}, err
	}
	saved.HasPassword = saved.PasswordEnc != ""
	saved.PasswordEnc = ""
	return saved, nil
}

func (s *Service) DeleteGBDevice(ctx context.Context, tenantID, id string) error {
	dev, err := s.store.GetGBDevice(ctx, tenantID, id)
	if err != nil {
		return err
	}
	if err := s.store.DeleteGBDevice(ctx, tenantID, id); err != nil {
		return err
	}
	_ = s.store.UpdateGBDeviceCamerasStatus(ctx, dev.GBDeviceID, StatusOffline, time.Now().UnixMilli())
	return nil
}

func (s *Service) SyncGBCatalog(ctx context.Context, tenantID, id string) error {
	if s.gb == nil {
		return ErrGBUnavailable
	}
	dev, err := s.store.GetGBDevice(ctx, tenantID, id)
	if err != nil {
		return err
	}
	if dev.Status != StatusOnline || dev.RemoteIP == "" || dev.RemotePort <= 0 {
		return ErrDeviceOffline
	}
	return s.gb.QueryCatalog(ctx, dev.GBDeviceID, dev.RemoteIP, dev.RemotePort)
}

// --- Camera CRUD ---

func (s *Service) decorateCamera(cam Camera) Camera {
	cam.HasStreamURL = cam.StreamURLEnc != ""
	cam.HasSubStreamURL = cam.SubStreamURLEnc != ""
	if cam.StreamURLEnc != "" {
		if plain, err := s.cipher.Open(cam.TenantID, cam.ID, cam.StreamURLEnc); err == nil {
			cam.StreamURL = MaskStreamURL(plain)
		}
	}
	if cam.SubStreamURLEnc != "" {
		if plain, err := s.cipher.Open(cam.TenantID, cam.ID, cam.SubStreamURLEnc); err == nil {
			cam.SubStreamURL = MaskStreamURL(plain)
		}
	}
	cam.StreamURLEnc = ""
	cam.SubStreamURLEnc = ""
	return cam
}

func (s *Service) ListCameras(ctx context.Context, filter CameraFilter) ([]Camera, error) {
	items, err := s.store.ListCameras(ctx, filter)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i] = s.decorateCamera(items[i])
	}
	return items, nil
}

func (s *Service) GetCamera(ctx context.Context, tenantID, id string) (Camera, error) {
	cam, err := s.store.GetCamera(ctx, tenantID, id)
	if err != nil {
		return Camera{}, err
	}
	return s.decorateCamera(cam), nil
}

type SaveCameraInput struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Code         string   `json:"code"`
	AccessType   string   `json:"accessType"`
	GBDeviceID   string   `json:"gbDeviceId"`
	GBChannelID  string   `json:"gbChannelId"`
	StreamURL    string   `json:"streamUrl"`
	SubStreamURL string   `json:"subStreamUrl"`
	Vendor       string   `json:"vendor"`
	SiteID       string   `json:"siteId"`
	BuildingID   string   `json:"buildingId"`
	FloorID      string   `json:"floorId"`
	X            *float64 `json:"x"`
	Y            *float64 `json:"y"`
	Enabled      *bool    `json:"enabled"`
}

func (s *Service) prepareStreamURL(tenantID, camID, prevAccessType, accessType, rawURL, existingEnc string, required bool) (string, error) {
	if rawURL = strings.TrimSpace(rawURL); rawURL != "" {
		if err := s.ValidatePullURL(accessType, rawURL); err != nil {
			return "", err
		}
		return s.cipher.Seal(tenantID, camID, rawURL)
	}
	if existingEnc == "" {
		if required {
			return "", Invalid("请填写主码流地址")
		}
		return "", nil
	}
	if prevAccessType != "" && prevAccessType != accessType {
		plain, err := s.cipher.Open(tenantID, camID, existingEnc)
		if err != nil {
			return "", err
		}
		if err := s.ValidatePullURL(accessType, plain); err != nil {
			return "", err
		}
	}
	return existingEnc, nil
}

func (s *Service) SaveCamera(ctx context.Context, tenantID string, in SaveCameraInput) (Camera, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.AccessType = strings.ToLower(strings.TrimSpace(in.AccessType))
	if in.AccessType == "" {
		in.AccessType = AccessTypeRTSP
	}
	if in.Name == "" {
		return Camera{}, Invalid("摄像头名称不能为空")
	}
	if !ValidAccessType(in.AccessType) {
		return Camera{}, Invalid("接入类型仅支持 gb28181、rtsp、rtmp、hls 或 flv")
	}
	now := time.Now().UnixMilli()
	var existing Camera
	var err error
	if in.ID != "" {
		existing, err = s.store.GetCamera(ctx, tenantID, in.ID)
		if err != nil {
			return Camera{}, err
		}
	} else {
		existing = Camera{
			ID:        NewID("cam"),
			TenantID:  tenantID,
			Status:    StatusUnknown,
			Enabled:   true,
			CreatedAt: now,
		}
	}

	prevAccessType := existing.AccessType
	existing.Name = in.Name
	existing.Code = strings.TrimSpace(in.Code)
	existing.AccessType = in.AccessType
	existing.Vendor = strings.TrimSpace(in.Vendor)
	existing.SiteID = strings.TrimSpace(in.SiteID)
	existing.BuildingID = strings.TrimSpace(in.BuildingID)
	existing.FloorID = strings.TrimSpace(in.FloorID)
	if (in.X != nil) != (in.Y != nil) {
		return Camera{}, Invalid("平面图坐标 X 与 Y 须同时提供或同时留空")
	}
	if in.X != nil && in.Y != nil {
		if math.IsNaN(*in.X) || math.IsInf(*in.X, 0) || *in.X < 0 || *in.X > 1 ||
			math.IsNaN(*in.Y) || math.IsInf(*in.Y, 0) || *in.Y < 0 || *in.Y > 1 {
			return Camera{}, Invalid("平面图坐标 X 与 Y 须在 0 到 1 之间")
		}
	}
	existing.X = in.X
	existing.Y = in.Y
	if in.Enabled != nil {
		existing.Enabled = *in.Enabled
	}

	if in.AccessType == AccessTypeGB28181 {
		in.GBDeviceID = strings.TrimSpace(in.GBDeviceID)
		in.GBChannelID = strings.TrimSpace(in.GBChannelID)
		if !ValidGBCode(in.GBDeviceID) || !ValidGBCode(in.GBChannelID) {
			return Camera{}, Invalid("国标摄像头须填写 10~20 位国标设备编号与通道编号")
		}
		existing.GBDeviceID = in.GBDeviceID
		existing.GBChannelID = in.GBChannelID
	} else {
		existing.StreamURLEnc, err = s.prepareStreamURL(tenantID, existing.ID, prevAccessType, in.AccessType, in.StreamURL, existing.StreamURLEnc, true)
		if err != nil {
			return Camera{}, err
		}
		existing.SubStreamURLEnc, err = s.prepareStreamURL(tenantID, existing.ID, prevAccessType, in.AccessType, in.SubStreamURL, existing.SubStreamURLEnc, false)
		if err != nil {
			return Camera{}, err
		}
	}
	existing.UpdatedAt = now
	saved, err := s.store.SaveCamera(ctx, existing)
	if err != nil {
		return Camera{}, err
	}
	return s.decorateCamera(saved), nil
}

func (s *Service) DeleteCamera(ctx context.Context, tenantID, id string) error {
	return s.store.DeleteCamera(ctx, tenantID, id)
}

// --- Bindings & 3-level Alarm Linkage ---

type BindingInput struct {
	TargetType string `json:"targetType"`
	TargetID   string `json:"targetId"`
	Priority   int    `json:"priority"`
	AutoPopup  bool   `json:"autoPopup"`
}

func (s *Service) ListBindings(ctx context.Context, tenantID, cameraID string) ([]CameraBinding, error) {
	if _, err := s.store.GetCamera(ctx, tenantID, cameraID); err != nil {
		return nil, err
	}
	return s.store.ListCameraBindings(ctx, tenantID, cameraID)
}

func (s *Service) ListTenantBindings(ctx context.Context, tenantID string) ([]CameraBinding, error) {
	return s.store.ListTenantBindings(ctx, tenantID)
}

func (s *Service) ReplaceBindings(ctx context.Context, tenantID, cameraID string, inputs []BindingInput) ([]CameraBinding, error) {
	if _, err := s.store.GetCamera(ctx, tenantID, cameraID); err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	seen := map[string]bool{}
	out := make([]CameraBinding, 0, len(inputs))
	for _, in := range inputs {
		tt := strings.ToLower(strings.TrimSpace(in.TargetType))
		tid := strings.TrimSpace(in.TargetID)
		if !ValidBindTargetType(tt) || tid == "" {
			return nil, Invalid("联动绑定目标类型或目标编号无效")
		}
		key := tt + "\x00" + tid
		if seen[key] {
			continue
		}
		seen[key] = true
		prio := in.Priority
		if prio <= 0 {
			prio = 100
		}
		out = append(out, CameraBinding{
			ID:         NewID("cb"),
			TenantID:   tenantID,
			CameraID:   cameraID,
			TargetType: tt,
			TargetID:   tid,
			Priority:   prio,
			AutoPopup:  in.AutoPopup,
			CreatedAt:  now,
		})
	}
	return s.store.ReplaceCameraBindings(ctx, tenantID, cameraID, out)
}

// MatchAlarmCameras resolves linked cameras using 4-tier fallback:
// 1) explicit device bindings, 2) floor bindings & cameras placed on the same floor,
// 3) building bindings & same-building cameras (when tiers 1-2 returned none),
// 4) explicit unit bindings (when tiers 1-3 returned none). Caps at 4 cameras.
func (s *Service) MatchAlarmCameras(ctx context.Context, tenantID, deviceID, floorID, buildingID, unitID string) ([]LinkedCamera, error) {
	const maxLinked = 4
	allCameras, err := s.store.ListCameras(ctx, CameraFilter{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	camByID := make(map[string]Camera, len(allCameras))
	for _, cam := range allCameras {
		if cam.Enabled {
			camByID[cam.ID] = cam
		}
	}
	if len(camByID) == 0 {
		return []LinkedCamera{}, nil
	}
	allBindings, err := s.store.ListTenantBindings(ctx, tenantID)
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	result := make([]LinkedCamera, 0, maxLinked)
	appendCamera := func(cam Camera, matchSource string, priority int, autoPopup bool) {
		if len(result) >= maxLinked || seen[cam.ID] {
			return
		}
		seen[cam.ID] = true
		result = append(result, LinkedCamera{
			Camera:      s.decorateCamera(cam),
			MatchSource: matchSource,
			Priority:    priority,
			AutoPopup:   autoPopup,
		})
	}
	appendFromBindings := func(targetType, targetID, matchSource string) {
		if targetID == "" || len(result) >= maxLinked {
			return
		}
		for _, b := range allBindings {
			if len(result) >= maxLinked {
				return
			}
			if b.TargetType != targetType || b.TargetID != targetID {
				continue
			}
			if cam, ok := camByID[b.CameraID]; ok {
				appendCamera(cam, matchSource, b.Priority, b.AutoPopup)
			}
		}
	}

	appendFromBindings(BindDevice, deviceID, "device")
	appendFromBindings(BindFloor, floorID, "floor")
	if floorID != "" && len(result) < maxLinked {
		for _, cam := range allCameras {
			if cam.Enabled && cam.FloorID == floorID {
				appendCamera(cam, "floor_point", 200, true)
			}
		}
	}
	if len(result) == 0 && buildingID != "" {
		appendFromBindings(BindBuilding, buildingID, "building")
		if len(result) == 0 {
			for _, cam := range allCameras {
				if cam.Enabled && cam.BuildingID == buildingID {
					appendCamera(cam, "building", 300, false)
				}
			}
		}
	}
	if len(result) == 0 && unitID != "" {
		appendFromBindings(BindUnit, unitID, "unit")
	}
	return result, nil
}

// --- On-Demand Playback, Connection Test, Snapshots & ZLM Hooks ---

func streamKey(cam Camera, profile string) (app, stream string) {
	if cam.AccessType == AccessTypeGB28181 {
		return appGB28181, fmt.Sprintf("gb_%s_%s", cam.GBDeviceID, cam.GBChannelID)
	}
	if profile == "sub" && cam.SubStreamURLEnc != "" {
		return appProxy, cam.ID + "_sub"
	}
	return appProxy, cam.ID + "_main"
}

func (s *Service) resolveOnlineGBDevice(ctx context.Context, tenantID, gbDeviceID string) (GBDevice, error) {
	if s.gb == nil {
		return GBDevice{}, ErrGBUnavailable
	}
	dev, err := s.store.FindGBDeviceByCode(ctx, gbDeviceID)
	if err != nil {
		return GBDevice{}, err
	}
	if dev.TenantID != tenantID {
		return GBDevice{}, ErrNotFound
	}
	if dev.Status != StatusOnline || dev.RemoteIP == "" || dev.RemotePort <= 0 {
		return GBDevice{}, ErrDeviceOffline
	}
	return dev, nil
}

func (s *Service) openGBRTPStream(ctx context.Context, cam Camera, stream string, playback bool, startUnix, endUnix int64) error {
	dev, err := s.resolveOnlineGBDevice(ctx, cam.TenantID, cam.GBDeviceID)
	if err != nil {
		return err
	}
	rtpIP := cmp.Or(s.cfg.ZLMRTCPublicIP, s.cfg.SIPHost)
	if rtpIP == "" {
		return Invalid("未配置 IOT_ZLM_RTP_HOST 或 IOT_GB28181_SIP_HOST，无法下发国标收流地址")
	}
	tcpPassive := dev.Transport != TransportUDP
	tcpMode := 0
	if tcpPassive {
		tcpMode = 1
	}
	var ssrcStr string
	var ssrcNum uint32
	if playback {
		ssrcStr, ssrcNum = s.gb.NextPlaybackSSRC()
	} else {
		ssrcStr, ssrcNum = s.gb.NextSSRC()
	}
	rtpPort, err := s.zlm.OpenRtpServer(ctx, stream, tcpMode, ssrcNum)
	if err != nil {
		return err
	}
	if playback {
		_, err = s.gb.StartPlayback(ctx, stream, dev.GBDeviceID, cam.GBChannelID, dev.RemoteIP, dev.RemotePort, rtpIP, rtpPort, tcpPassive, ssrcStr, startUnix, endUnix)
	} else {
		_, err = s.gb.StartPlay(ctx, stream, dev.GBDeviceID, cam.GBChannelID, dev.RemoteIP, dev.RemotePort, rtpIP, rtpPort, tcpPassive, ssrcStr)
	}
	if err != nil {
		_ = s.zlm.CloseRtpServer(context.Background(), stream)
		return err
	}
	s.mu.Lock()
	s.gbStreams[stream] = true
	s.mu.Unlock()
	return nil
}

func (s *Service) startProxyStream(ctx context.Context, cam Camera, profile, app, stream string) error {
	enc := cam.StreamURLEnc
	if profile == "sub" && cam.SubStreamURLEnc != "" {
		enc = cam.SubStreamURLEnc
	}
	plainURL, err := s.cipher.Open(cam.TenantID, cam.ID, enc)
	if err != nil {
		return err
	}
	if err := s.ValidatePullURL(cam.AccessType, plainURL); err != nil {
		return err
	}
	key, err := s.zlm.AddStreamProxy(ctx, app, stream, plainURL)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.proxyKeys[app+"/"+stream] = key
	s.mu.Unlock()
	return nil
}

func (s *Service) ensureStreamActive(ctx context.Context, cam Camera, profile string) (string, string, error) {
	if !s.MediaConfigured() {
		return "", "", ErrMediaUnavailable
	}
	s.syncZLMWebRTCHost(ctx)
	app, stream := streamKey(cam, profile)
	_, err, _ := s.startGroup.Do(app+"/"+stream, func() (any, error) {
		if alive, err := s.zlm.StreamAlive(ctx, app, stream); err == nil && alive {
			return nil, nil
		}
		if cam.AccessType == AccessTypeGB28181 {
			return nil, s.openGBRTPStream(ctx, cam, stream, false, 0, 0)
		}
		return nil, s.startProxyStream(ctx, cam, profile, app, stream)
	})
	if err != nil {
		return "", "", err
	}
	return app, stream, nil
}

func (s *Service) getEnabledCamera(ctx context.Context, tenantID, cameraID string) (Camera, error) {
	cam, err := s.store.GetCamera(ctx, tenantID, cameraID)
	if err != nil {
		return Camera{}, err
	}
	if !cam.Enabled {
		return Camera{}, Invalid("该摄像头已停用")
	}
	return cam, nil
}

func (s *Service) issuePlaySession(tenantID, userID string, cam Camera, profile, app, stream string, includeSub bool) (PlaySession, error) {
	token, exp, err := s.tokens.Issue(tenantID, userID, cam.ID, app, stream, time.Now())
	if err != nil {
		return PlaySession{}, err
	}
	return PlaySession{
		CameraID:     cam.ID,
		CameraName:   cam.Name,
		Profile:      profile,
		App:          app,
		Stream:       stream,
		Token:        token,
		ExpiresAt:    exp,
		WebRTCURL:    "/api/v1/cameras/stream/webrtc?token=" + url.QueryEscape(token),
		FLVURL:       "/api/v1/cameras/stream/flv?token=" + url.QueryEscape(token),
		Preferred:    "webrtc",
		HasSubStream: includeSub && cam.SubStreamURLEnc != "",
	}, nil
}

// StartPlaySession prepares an on-demand stream and signs a 60s PlayToken.
func (s *Service) StartPlaySession(ctx context.Context, tenantID, userID, cameraID, profile string) (PlaySession, error) {
	cam, err := s.getEnabledCamera(ctx, tenantID, cameraID)
	if err != nil {
		return PlaySession{}, err
	}
	if profile != "sub" || cam.SubStreamURLEnc == "" {
		profile = "main"
	}
	app, stream, err := s.ensureStreamActive(ctx, cam, profile)
	if err != nil {
		return PlaySession{}, err
	}
	return s.issuePlaySession(tenantID, userID, cam, profile, app, stream, true)
}

func (s *Service) waitStreamAlive(ctx context.Context, app, stream string, attempts int, interval time.Duration) (bool, error) {
	for i := range attempts {
		if ok, _ := s.zlm.StreamAlive(ctx, app, stream); ok {
			return true, nil
		}
		if i+1 == attempts {
			break
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false, ctx.Err()
		case <-timer.C:
		}
	}
	return false, nil
}

// TestCamera verifies camera reachability and updates its status.
func (s *Service) TestCamera(ctx context.Context, tenantID, cameraID string) (Camera, error) {
	cam, err := s.store.GetCamera(ctx, tenantID, cameraID)
	if err != nil {
		return Camera{}, err
	}
	now := time.Now().UnixMilli()
	if !s.MediaConfigured() {
		return Camera{}, ErrMediaUnavailable
	}
	app, stream, err := s.ensureStreamActive(ctx, cam, "main")
	if err != nil {
		_ = s.store.UpdateCameraStatus(ctx, tenantID, cam.ID, StatusOffline, now, err.Error())
		return Camera{}, err
	}
	alive, err := s.waitStreamAlive(ctx, app, stream, 8, 500*time.Millisecond)
	if err != nil {
		return Camera{}, err
	}
	if alive {
		_ = s.store.UpdateCameraStatus(ctx, tenantID, cam.ID, StatusOnline, now, "")
	} else {
		_ = s.store.UpdateCameraStatus(ctx, tenantID, cam.ID, StatusOffline, now, "未能在 4 秒内拉取到有效媒体流")
	}
	return s.GetCamera(ctx, tenantID, cam.ID)
}

// CaptureSnapshot pulls a JPEG frame from the camera via ZLM getSnap.
func (s *Service) CaptureSnapshot(ctx context.Context, tenantID, cameraID string) ([]byte, Camera, error) {
	cam, err := s.getEnabledCamera(ctx, tenantID, cameraID)
	if err != nil {
		return nil, Camera{}, err
	}
	app, stream, err := s.ensureStreamActive(ctx, cam, "main")
	if err != nil {
		return nil, Camera{}, err
	}
	if _, err := s.waitStreamAlive(ctx, app, stream, 6, 400*time.Millisecond); err != nil {
		return nil, Camera{}, err
	}
	snap, err := s.zlm.GetSnap(ctx, s.zlm.InternalStreamRTSPURL(app, stream), 10)
	if err != nil {
		return nil, Camera{}, err
	}
	return snap, s.decorateCamera(cam), nil
}

// HandleZLMStreamNoneReader stops idle GB28181 dialogs or pull proxies when no viewer remains.
// Returns false when an alarm clip recording is still active on this stream.
func (s *Service) HandleZLMStreamNoneReader(ctx context.Context, app, stream string) bool {
	proxyMapKey := app + "/" + stream
	s.mu.Lock()
	if s.activeClips[proxyMapKey] > 0 {
		s.mu.Unlock()
		return false
	}
	isGB := s.gbStreams[stream]
	delete(s.gbStreams, stream)
	proxyKey := s.proxyKeys[proxyMapKey]
	delete(s.proxyKeys, proxyMapKey)
	s.mu.Unlock()

	if isGB || app == appGB28181 {
		if s.gb != nil {
			_ = s.gb.StopPlay(ctx, stream)
		}
		if s.MediaConfigured() {
			_ = s.zlm.CloseRtpServer(ctx, stream)
		}
		return true
	}
	if proxyKey != "" && s.MediaConfigured() {
		_ = s.zlm.DelStreamProxy(ctx, proxyKey)
	}
	return true
}

// HandleZLMRTPTimeout cleans up a GB28181 SIP dialog if RTP stream timed out.
func (s *Service) HandleZLMRTPTimeout(ctx context.Context, streamID string) {
	s.mu.Lock()
	delete(s.gbStreams, streamID)
	s.mu.Unlock()
	if s.gb != nil {
		_ = s.gb.StopPlay(ctx, streamID)
	}
}

// ControlPTZ sends a GB/T 28181 PTZ command (up/down/left/right/zoom_in/zoom_out/stop).
func (s *Service) ControlPTZ(ctx context.Context, tenantID, cameraID, cmd string, speed int) error {
	cam, err := s.getEnabledCamera(ctx, tenantID, cameraID)
	if err != nil {
		return err
	}
	if cam.AccessType != AccessTypeGB28181 {
		return Invalid("仅 GB/T 28181 国标摄像头支持云台控制")
	}
	dev, err := s.resolveOnlineGBDevice(ctx, tenantID, cam.GBDeviceID)
	if err != nil {
		return err
	}
	return s.gb.SendPTZ(ctx, dev.GBDeviceID, cam.GBChannelID, dev.RemoteIP, dev.RemotePort, cmd, speed)
}

// QueryRecordings lists historical recordings for a GB/T 28181 NVR channel or local ZLM MP4 clips.
func (s *Service) QueryRecordings(ctx context.Context, tenantID, cameraID string, start, end time.Time) ([]RecordingItem, error) {
	cam, err := s.getEnabledCamera(ctx, tenantID, cameraID)
	if err != nil {
		return nil, err
	}
	if !end.After(start) {
		return nil, Invalid("结束时间须晚于开始时间")
	}
	if cam.AccessType == AccessTypeGB28181 {
		dev, err := s.resolveOnlineGBDevice(ctx, tenantID, cam.GBDeviceID)
		if err != nil {
			return nil, err
		}
		items, err := s.gb.QueryRecordInfo(ctx, dev.GBDeviceID, cam.GBChannelID, dev.RemoteIP, dev.RemotePort, start.Format("2006-01-02T15:04:05"), end.Format("2006-01-02T15:04:05"))
		if err != nil {
			return nil, err
		}
		out := make([]RecordingItem, 0, len(items))
		for i, it := range items {
			out = append(out, RecordingItem{
				ID:        fmt.Sprintf("gb-%d", i+1),
				Name:      cmp.Or(it.Name, fmt.Sprintf("%s ~ %s", it.StartTime, it.EndTime)),
				Source:    "gb28181",
				StartTime: it.StartTime,
				EndTime:   it.EndTime,
				FilePath:  it.FilePath,
			})
		}
		return out, nil
	}
	if !s.MediaConfigured() {
		return []RecordingItem{}, nil
	}
	app, stream := streamKey(cam, "main")
	paths, err := s.zlm.GetMP4RecordFiles(ctx, app, stream, start.Format("2006-01-02"))
	if err != nil {
		return []RecordingItem{}, nil
	}
	out := make([]RecordingItem, 0, len(paths))
	for i, p := range paths {
		out = append(out, RecordingItem{
			ID:        fmt.Sprintf("mp4-%d", i+1),
			Name:      p,
			Source:    "zlm_mp4",
			StartTime: start.Format("2006-01-02"),
			FilePath:  p,
		})
	}
	return out, nil
}

// StartPlaybackSession starts an on-demand GB/T 28181 NVR playback stream via ZLM and signs a PlayToken.
func (s *Service) StartPlaybackSession(ctx context.Context, tenantID, userID, cameraID string, start, end time.Time) (PlaySession, error) {
	cam, err := s.getEnabledCamera(ctx, tenantID, cameraID)
	if err != nil {
		return PlaySession{}, err
	}
	if cam.AccessType != AccessTypeGB28181 {
		return PlaySession{}, Invalid("仅 GB/T 28181 国标摄像头支持历史录像流回放")
	}
	if !s.MediaConfigured() {
		return PlaySession{}, ErrMediaUnavailable
	}
	if !end.After(start) {
		return PlaySession{}, Invalid("回放结束时间须晚于开始时间")
	}
	s.syncZLMWebRTCHost(ctx)
	stream := fmt.Sprintf("gb_pb_%s_%d", cam.GBChannelID, time.Now().UnixMilli())
	if err := s.openGBRTPStream(ctx, cam, stream, true, start.Unix(), end.Unix()); err != nil {
		return PlaySession{}, err
	}
	return s.issuePlaySession(tenantID, userID, cam, "playback", appGB28181, stream, false)
}

func (s *Service) ensureZLMRecordPath(ctx context.Context) {
	if s.mp4PathSynced.Load() || !s.MediaConfigured() {
		return
	}
	if err := s.zlm.SetServerConfig(ctx, map[string]string{
		"protocol.mp4_save_path": "./www",
		"record.fastStart":       "1",
	}); err != nil {
		s.log.Warn("sync zlm mp4_save_path failed", "error", err)
		return
	}
	s.mp4PathSynced.Store(true)
}

// StartAlarmClipRecord starts a short (default 30s, max 60s) MP4 clip recording on ZLM for evidence retention.
// When onComplete is provided, the recorded MP4 bytes are fetched after stop and delivered to the callback.
func (s *Service) StartAlarmClipRecord(ctx context.Context, tenantID, cameraID string, seconds int, maxBytes int64, onComplete func(Camera, []byte, error)) error {
	if seconds <= 0 {
		seconds = 30
	}
	if seconds > 60 {
		seconds = 60
	}
	cam, err := s.getEnabledCamera(ctx, tenantID, cameraID)
	if err != nil {
		return err
	}
	s.ensureZLMRecordPath(ctx)
	app, stream, err := s.ensureStreamActive(ctx, cam, "main")
	if err != nil {
		return err
	}
	if _, err := s.waitStreamAlive(ctx, app, stream, 6, 400*time.Millisecond); err != nil {
		return err
	}
	period := time.Now().Format("2006-01-02")
	beforeSet := map[string]bool{}
	if existing, err := s.zlm.GetMP4RecordFiles(ctx, app, stream, period); err == nil {
		for _, p := range existing {
			beforeSet[p] = true
		}
	}
	streamKeyStr := app + "/" + stream
	s.mu.Lock()
	s.activeClips[streamKeyStr]++
	s.mu.Unlock()
	if err := s.zlm.StartRecord(ctx, app, stream, seconds); err != nil {
		s.mu.Lock()
		if s.activeClips[streamKeyStr] <= 1 {
			delete(s.activeClips, streamKeyStr)
		} else {
			s.activeClips[streamKeyStr]--
		}
		s.mu.Unlock()
		return err
	}
	camMeta := s.decorateCamera(cam)
	go func() {
		defer func() {
			s.mu.Lock()
			if s.activeClips[streamKeyStr] <= 1 {
				delete(s.activeClips, streamKeyStr)
			} else {
				s.activeClips[streamKeyStr]--
			}
			s.mu.Unlock()
		}()
		timer := time.NewTimer(time.Duration(seconds) * time.Second)
		defer timer.Stop()
		<-timer.C

		stopCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = s.zlm.StopRecord(stopCtx, app, stream)
		if onComplete == nil {
			return
		}
		// Poll briefly for ZLM to finalize and rename the temporary MP4 file.
		var pickedPeriod, pickedFile string
		periods := []string{time.Now().Format("2006-01-02")}
		if periods[0] != period {
			periods = append(periods, period)
		}
		for attempt := 0; attempt < 12 && pickedFile == ""; attempt++ {
			if attempt > 0 {
				time.Sleep(500 * time.Millisecond)
			}
			for _, p := range periods {
				files, err := s.zlm.GetMP4RecordFiles(stopCtx, app, stream, p)
				if err != nil {
					continue
				}
				for i := len(files) - 1; i >= 0; i-- {
					name := files[i]
					if strings.HasPrefix(name, ".") || !strings.HasSuffix(strings.ToLower(name), ".mp4") {
						continue
					}
					if p != period || !beforeSet[name] {
						pickedPeriod, pickedFile = p, name
						break
					}
				}
				if pickedFile != "" {
					break
				}
			}
		}
		if pickedFile == "" {
			onComplete(camMeta, nil, errors.New("未获取到录制的 MP4 文件"))
			return
		}
		data, err := s.zlm.DownloadMP4Record(stopCtx, app, stream, pickedPeriod, pickedFile, maxBytes)
		onComplete(camMeta, data, err)
	}()
	return nil
}
