package video

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/video/gb28181"
)

// keeps the stored one, ClearPassword removes it.
type LiveConfigInput struct {
	Enabled          bool   `json:"enabled"`
	AccessMode       string `json:"accessMode"`
	BrandTemplate    string `json:"brandTemplate"`
	Host             string `json:"host"`
	RTSPPort         int    `json:"rtspPort"`
	ONVIFPort        int    `json:"onvifPort"`
	Channel          int    `json:"channel"`
	NVR              bool   `json:"nvr"`
	MainProfileToken string `json:"mainProfileToken"`
	SubProfileToken  string `json:"subProfileToken"`
	ManualURL        bool   `json:"manualUrl"`
	MainStreamURL    string `json:"mainStreamUrl"`
	SubStreamURL     string `json:"subStreamUrl"`
	DefaultStream    string `json:"defaultStream"`
	TranscodeMode    string `json:"transcodeMode"`
	TranscodeProfile string `json:"transcodeProfile"`
	SourceBFrames    bool   `json:"sourceBFrames"`
	Username         string `json:"username"`
	Password         string `json:"password"`
	ClearPassword    bool   `json:"clearPassword"`
	Stream           string `json:"stream,omitempty"`
	GBDeviceID       string `json:"gbDeviceId"`
	GBChannelID      string `json:"gbChannelId"`
}

// ValidationError is a user-correctable input problem.
type ValidationError struct{ Msg string }

func (e ValidationError) Error() string { return e.Msg }

func invalid(format string, args ...any) error { return ValidationError{fmt.Sprintf(format, args...)} }

// GetConfig returns the camera's live configuration without secrets.
func (s *Service) GetConfig(ctx context.Context, tenant, camera string) (model.CameraLiveConfig, error) {
	if s.store == nil {
		return model.CameraLiveConfig{}, ErrNotDeployed
	}
	cfg, err := s.store.GetCameraLiveConfig(ctx, tenant, camera)
	if errors.Is(err, model.ErrNotFound) {
		cfg = model.CameraLiveConfig{TenantID: tenant, CameraID: camera, AccessMode: "RTSP", BrandTemplate: "hikvision", Channel: 1, DefaultStream: "sub", TranscodeMode: transcodeOff, MediaNodeID: "default"}
	} else if err != nil {
		return cfg, err
	}
	if cred, err := s.store.GetCameraCredential(ctx, tenant, camera); err == nil {
		cfg.HasPassword = true
		if c, openErr := s.seal.open(cred); openErr == nil {
			cfg.Username = c.Username
			cfg.HasPassword = c.Password != ""
		}
	}
	return cfg, nil
}

// liveConfigured reports whether a configuration names a stream source.
func liveConfigured(cfg model.CameraLiveConfig) bool {
	if cfg.AccessMode == accessGB {
		return cfg.GBDeviceID != "" && cfg.GBChannelID != ""
	}
	return cfg.MainStreamURL != ""
}

const accessGB = "GB28181"

// LiveSummaries returns safe per-camera live state for list views.
func (s *Service) LiveSummaries(ctx context.Context, tenant string, cameras []string) map[string]map[string]any {
	out := map[string]map[string]any{}
	if s.store == nil || len(cameras) == 0 {
		return out
	}
	rows, err := s.store.ListCameraLiveConfigs(ctx, tenant, cameras)
	if err != nil {
		return out
	}
	for id, cfg := range rows {
		item := map[string]any{"configured": liveConfigured(cfg), "enabled": cfg.Enabled, "accessMode": cfg.AccessMode, "transcodeMode": cfg.TranscodeMode}
		if cfg.LastTest != nil {
			item["testStatus"], item["testedAt"] = cfg.LastTest.Status, cfg.LastTest.TestedAt
		}
		if cfg.LastPlayableAt > 0 {
			item["lastPlayableAt"] = cfg.LastPlayableAt
		}
		out[id] = item
	}
	return out
}

func (s *Service) credentials(ctx context.Context, tenant, camera string) (Credentials, error) {
	sealed, err := s.store.GetCameraCredential(ctx, tenant, camera)
	if errors.Is(err, model.ErrNotFound) {
		return Credentials{}, nil
	}
	if err != nil {
		return Credentials{}, err
	}
	return s.seal.open(sealed)
}

// resolveInput normalizes a form into a stored configuration and the
// credentials to use. ONVIF stream URIs are fetched from the device and
// validated here; browsers never supply the final ONVIF URI.
func (s *Service) resolveInput(ctx context.Context, tenant, camera string, in LiveConfigInput) (model.CameraLiveConfig, Credentials, error) {
	stored, err := s.credentials(ctx, tenant, camera)
	if err != nil {
		stored = Credentials{}
	}
	cred := Credentials{Username: strings.TrimSpace(in.Username), Password: in.Password}
	if in.ClearPassword {
		cred.Password = ""
	} else if cred.Password == "" {
		cred.Password = stored.Password
	}
	if len(cred.Username) > 128 || len(cred.Password) > 256 || strings.ContainsAny(cred.Username, "\r\n\x00") || strings.ContainsAny(cred.Password, "\r\n\x00") {
		return model.CameraLiveConfig{}, cred, invalid("用户名或密码长度或字符无效")
	}
	cfg := model.CameraLiveConfig{TenantID: tenant, CameraID: camera, Enabled: in.Enabled, AccessMode: strings.ToUpper(strings.TrimSpace(in.AccessMode)), BrandTemplate: strings.TrimSpace(in.BrandTemplate), Host: strings.TrimSpace(in.Host), RTSPPort: in.RTSPPort, ONVIFPort: in.ONVIFPort, Channel: in.Channel, NVR: in.NVR, DefaultStream: in.DefaultStream, TranscodeMode: in.TranscodeMode, TranscodeProfile: in.TranscodeProfile, SourceBFrames: in.SourceBFrames, MediaNodeID: "default", UpdatedAt: s.now().UnixMilli()}
	if _, ok := findBrand(cfg.BrandTemplate); !ok {
		cfg.BrandTemplate = "generic"
	}
	if cfg.Channel == 0 {
		cfg.Channel = 1
	}
	switch cfg.TranscodeMode {
	case "":
		cfg.TranscodeMode = transcodeOff
	case transcodeOff, transcodeAuto:
	case transcodeFixed:
		if p, ok := findProfile(cfg.TranscodeProfile); !ok || !p.Transcode {
			return cfg, cred, invalid("请选择有效的兼容输出规格")
		}
	default:
		return cfg, cred, invalid("转码策略无效")
	}
	if cfg.TranscodeProfile != "" {
		if _, ok := findProfile(cfg.TranscodeProfile); !ok {
			return cfg, cred, invalid("输出规格无效")
		}
	}
	switch cfg.AccessMode {
	case "ONVIF":
		if cfg.Host == "" {
			return cfg, cred, invalid("请填写设备地址")
		}
		if cfg.ONVIFPort == 0 {
			cfg.ONVIFPort = 80
		}
		if strings.TrimSpace(in.MainProfileToken) == "" {
			return cfg, cred, invalid("请先查询并选择主码流媒体配置")
		}
		cfg.MainProfileToken, cfg.SubProfileToken = strings.TrimSpace(in.MainProfileToken), strings.TrimSpace(in.SubProfileToken)
		client := s.guard.newONVIF(cfg.Host, cfg.ONVIFPort, cred, 8*time.Second)
		if cfg.MainStreamURL, err = client.StreamURI(ctx, cfg.MainProfileToken); err != nil {
			return cfg, cred, err
		}
		if cfg.SubProfileToken != "" {
			if cfg.SubStreamURL, err = client.StreamURI(ctx, cfg.SubProfileToken); err != nil {
				return cfg, cred, err
			}
		}
	case "RTSP":
		cfg.ManualURL = in.ManualURL || cfg.BrandTemplate == "generic"
		if cfg.ManualURL {
			if cfg.MainStreamURL, err = cleanStreamURL(in.MainStreamURL); err != nil {
				return cfg, cred, invalid("主码流地址：%v", err)
			}
			if strings.TrimSpace(in.SubStreamURL) != "" {
				if cfg.SubStreamURL, err = cleanStreamURL(in.SubStreamURL); err != nil {
					return cfg, cred, invalid("子码流地址：%v", err)
				}
			}
		} else {
			if cfg.MainStreamURL, err = buildTemplateURL(cfg.BrandTemplate, cfg.Host, cfg.RTSPPort, cfg.Channel, false); err != nil {
				return cfg, cred, invalid("%v", err)
			}
			cfg.SubStreamURL, _ = buildTemplateURL(cfg.BrandTemplate, cfg.Host, cfg.RTSPPort, cfg.Channel, true)
		}
	case accessGB:
		cfg.GBDeviceID, cfg.GBChannelID = strings.TrimSpace(in.GBDeviceID), strings.TrimSpace(in.GBChannelID)
		if cfg.GBChannelID == "" {
			cfg.GBChannelID = cfg.GBDeviceID
		}
		if !gb28181.ValidID(cfg.GBDeviceID) || !gb28181.ValidID(cfg.GBChannelID) {
			return cfg, cred, invalid("请选择国标设备和通道（20 位编号）")
		}
		device, err := s.store.GetGBDevice(ctx, cfg.GBDeviceID)
		if err != nil || device.TenantID != tenant {
			return cfg, cred, invalid("国标设备不存在，请先在“国标设备”中添加")
		}
		// The device authenticates at registration; cameras keep no account.
		cred = Credentials{}
		cfg.BrandTemplate, cfg.Host, cfg.RTSPPort, cfg.ONVIFPort, cfg.Channel, cfg.NVR = "", "", 0, 0, 0, false
		cfg.DefaultStream = "main"
		return cfg, cred, nil
	default:
		return cfg, cred, invalid("接入方式须为 ONVIF、RTSP 或 GB28181")
	}
	for _, raw := range []string{cfg.MainStreamURL, cfg.SubStreamURL} {
		if raw == "" {
			continue
		}
		if _, err := s.guard.pinnedRTSP(ctx, raw); err != nil {
			return cfg, cred, invalid("流地址未通过目标地址校验：%v", err)
		}
	}
	if cfg.DefaultStream != "main" && cfg.DefaultStream != "sub" {
		cfg.DefaultStream = "sub"
	}
	if cfg.SubStreamURL == "" {
		cfg.DefaultStream = "main"
	}
	return cfg, cred, nil
}

func cleanStreamURL(raw string) (string, error) {
	u, err := parseStreamURL(raw)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// SaveConfig stores the configuration and credentials. Existing sessions of
// the camera are ended because their source may have changed.
func (s *Service) SaveConfig(ctx context.Context, tenant, camera string, in LiveConfigInput) (model.CameraLiveConfig, error) {
	if s.store == nil {
		return model.CameraLiveConfig{}, ErrNotDeployed
	}
	cfg, cred, err := s.resolveInput(ctx, tenant, camera, in)
	if err != nil {
		return cfg, err
	}
	if previous, getErr := s.store.GetCameraLiveConfig(ctx, tenant, camera); getErr == nil {
		cfg.LastPlayableAt = previous.LastPlayableAt
		if fingerprint(previous, Credentials{}) != fingerprint(cfg, Credentials{}) {
			cfg.LastPlayableAt = 0
		}
	}
	if memo, ok := s.memo(tenant, camera); ok && memo.fingerprint == fingerprint(cfg, cred) {
		result := memo.result
		cfg.LastTest = &result
	}
	switch {
	case in.ClearPassword && cred.Username == "":
		if err := s.store.DeleteCameraCredential(ctx, tenant, camera); err != nil {
			return cfg, err
		}
	case cred.Username != "" || cred.Password != "":
		sealed, sealErr := s.seal.seal(tenant, camera, cred)
		if sealErr != nil {
			return cfg, sealErr
		}
		if err := s.store.SaveCameraCredential(ctx, sealed); err != nil {
			return cfg, err
		}
	default:
		if err := s.store.DeleteCameraCredential(ctx, tenant, camera); err != nil {
			return cfg, err
		}
	}
	if err := s.store.SaveCameraLiveConfig(ctx, cfg); err != nil {
		return cfg, err
	}
	if s.active() {
		s.mgr.stopCamera(tenant, camera, "live configuration changed")
	}
	cfg.Username, cfg.HasPassword = cred.Username, cred.Password != ""
	return cfg, nil
}

// ONVIFProfiles queries a device's media profiles for the form.
func (s *Service) ONVIFProfiles(ctx context.Context, tenant, camera string, in LiveConfigInput) ([]ONVIFProfile, error) {
	if !s.cfg.Deployed() {
		return nil, ErrNotDeployed
	}
	stored, _ := s.credentials(ctx, tenant, camera)
	cred := Credentials{Username: strings.TrimSpace(in.Username), Password: in.Password}
	if cred.Password == "" && !in.ClearPassword {
		cred.Password = stored.Password
	}
	if strings.TrimSpace(in.Host) == "" {
		return nil, invalid("请填写设备地址")
	}
	port := in.ONVIFPort
	if port == 0 {
		port = 80
	}
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return s.guard.newONVIF(strings.TrimSpace(in.Host), port, cred, 8*time.Second).Profiles(c)
}

// Test runs the connection test on the form values (or the stored
// configuration when in is nil). The result distinguishes network,
// authentication, stream and codec problems, and only reports PLAYABLE after
// the media server received ready video frames.
func (s *Service) Test(ctx context.Context, tenant, camera string, in *LiveConfigInput) (model.CameraLiveTest, error) {
	if !s.cfg.Deployed() {
		return model.CameraLiveTest{}, ErrNotDeployed
	}
	var cfg model.CameraLiveConfig
	var cred Credentials
	var err error
	variant := "main"
	if in == nil {
		stored, getErr := s.store.GetCameraLiveConfig(ctx, tenant, camera)
		if getErr != nil {
			return model.CameraLiveTest{}, ErrNotConfigured
		}
		cfg = stored
		if cred, err = s.credentials(ctx, tenant, camera); err != nil {
			return model.CameraLiveTest{}, invalid("%v", err)
		}
		variant = cfg.DefaultStream
	} else {
		if in.Stream == "sub" {
			variant = "sub"
		}
		cfg, cred, err = s.resolveInput(ctx, tenant, camera, *in)
		if err != nil {
			var pe *probeError
			if errors.As(err, &pe) {
				return s.finishTest(tenant, camera, cfg, cred, model.CameraLiveTest{Status: pe.Status, Message: pe.Detail, Stream: variant, TestedAt: s.now().UnixMilli()}, in == nil), nil
			}
			return model.CameraLiveTest{}, err
		}
	}
	if cfg.AccessMode == accessGB {
		return s.finishTest(tenant, camera, cfg, cred, s.testGB(ctx, tenant, cfg), in == nil), nil
	}
	raw := cfg.MainStreamURL
	if variant == "sub" && cfg.SubStreamURL != "" {
		raw = cfg.SubStreamURL
	} else {
		variant = "main"
	}
	result := model.CameraLiveTest{Stream: variant, TestedAt: s.now().UnixMilli()}
	pinned, err := s.guard.pinnedRTSP(ctx, raw)
	if err != nil {
		result.Status, result.Message = StatusTargetDenied, err.Error()
		return s.finishTest(tenant, camera, cfg, cred, result, in == nil), nil
	}
	sdp, err := s.guard.describe(ctx, pinned.String(), cred, 8*time.Second)
	if err != nil {
		var pe *probeError
		if errors.As(err, &pe) {
			result.Status, result.Message = pe.Status, pe.Detail
		} else {
			result.Status, result.Message = StatusProtocolError, "连接测试失败"
		}
		return s.finishTest(tenant, camera, cfg, cred, result, in == nil), nil
	}
	result.VideoCodec, result.H264Profile, result.AudioCodec = sdp.VideoCodec, sdp.H264Profile, sdp.AudioCodec
	if !s.active() || !s.mediaHealthy() {
		result.Status, result.Message = StatusMediaUnavailable, "摄像头 RTSP 应答正常，但媒体服务不可用，无法确认画面"
		return s.finishTest(tenant, camera, cfg, cred, result, in == nil), nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, s.cfg.StartTimeout+5*time.Second)
	info, err := s.mgr.probe(probeCtx, sourceSpec{URL: pinned.String(), Cred: cred}, 10*time.Second)
	cancel()
	if err != nil {
		result.Status, result.Message = StatusMediaFailed, "摄像头应答正常，但媒体服务未能取到画面："+truncate(redactText(err.Error()), 160)
		return s.finishTest(tenant, camera, cfg, cred, result, in == nil), nil
	}
	s.classify(&result, info, cfg)
	return s.finishTest(tenant, camera, cfg, cred, result, in == nil), nil
}

// classify reports playability from the media server's view of the stream.
func (s *Service) classify(result *model.CameraLiveTest, info mediaInfo, cfg model.CameraLiveConfig) {
	result.MediaVerified = true
	if v, ok := info.video(); ok {
		result.VideoCodec, result.Width, result.Height, result.FPS = v.Codec, v.Width, v.Height, v.FPS
	}
	if a, ok := info.audio(); ok {
		result.AudioCodec = a.Codec
	}
	transcodeOK := s.transcodeCap && cfg.TranscodeMode != transcodeOff
	switch result.VideoCodec {
	case "H264":
		result.Status, result.Message = StatusPlayable, "媒体服务已收到 H.264 画面，可直接播放"
		if cfg.SourceBFrames {
			result.Message += "；源含 B 帧，WebRTC 需转码，HLS 可直接播放"
			result.NeedTranscode = true
		}
	case "H265":
		result.NeedTranscode = true
		if transcodeOK {
			result.Status, result.Message = StatusTranscodeRequired, "源为 H.265：支持 H.265 的浏览器直接播放，其他浏览器将转码为 H.264"
		} else {
			result.Status, result.Message = StatusCodecIncompatible, "源为 H.265：仅支持 H.265 的浏览器可以播放；需要通用播放时请启用转码或改用 H.264 码流"
		}
	default:
		result.NeedTranscode = true
		if transcodeOK {
			result.Status, result.Message = StatusTranscodeRequired, "源视频编码 "+result.VideoCodec+" 需转码后播放"
		} else {
			result.Status, result.Message = StatusCodecIncompatible, "源视频编码 "+result.VideoCodec+" 浏览器无法直接播放"
		}
	}
}

// testGB checks a GB28181 channel: the device must be registered and online,
// accept the INVITE, and its media must reach the media server.
func (s *Service) testGB(ctx context.Context, tenant string, cfg model.CameraLiveConfig) model.CameraLiveTest {
	result := model.CameraLiveTest{Stream: "main", TestedAt: s.now().UnixMilli()}
	if s.gb == nil {
		result.Status, result.Message = StatusMediaUnavailable, errGBUnavailable.Error()
		return result
	}
	d, err := s.store.GetGBDevice(ctx, cfg.GBDeviceID)
	switch {
	case err != nil || d.TenantID != tenant:
		result.Status, result.Message = StatusTargetDenied, errGBMissing.Error()
		return result
	case !d.Enabled:
		result.Status, result.Message = StatusTargetDenied, errGBDisabled.Error()
		return result
	case !gbOnline(d, s.now()):
		result.Status, result.Message = StatusUnreachable, errGBOffline.Error()
		return result
	case !s.mediaHealthy():
		result.Status, result.Message = StatusMediaUnavailable, "国标设备在线，但媒体服务不可用，无法确认画面"
		return result
	}
	probeCtx, cancel := context.WithTimeout(ctx, s.cfg.StartTimeout+15*time.Second)
	info, err := s.mgr.probe(probeCtx, sourceSpec{GB: &gbTarget{Tenant: tenant, DeviceID: cfg.GBDeviceID, ChannelID: cfg.GBChannelID}}, s.cfg.StartTimeout)
	cancel()
	var inviteErr *gb28181.InviteError
	switch {
	case errors.As(err, &inviteErr) && inviteErr.Status == 404:
		result.Status, result.Message = StatusStreamNotFound, "设备没有该通道："+inviteErr.Error()
	case errors.As(err, &inviteErr) && (inviteErr.Status == 401 || inviteErr.Status == 403):
		result.Status, result.Message = StatusAuthFailed, inviteErr.Error()
	case errors.As(err, &inviteErr):
		result.Status, result.Message = StatusProtocolError, inviteErr.Error()
	case errors.Is(err, errGBNoMediaIP):
		result.Status, result.Message = StatusMediaUnavailable, err.Error()
	case err != nil:
		result.Status, result.Message = StatusMediaFailed, "设备已应答点播，但媒体服务未收到画面："+truncate(redactText(err.Error()), 120)+"；请检查 IOT_GB28181_MEDIA_IP 以及 RTP 端口范围是否对设备开放"
	default:
		s.classify(&result, info, cfg)
	}
	return result
}

func (s *Service) finishTest(tenant, camera string, cfg model.CameraLiveConfig, cred Credentials, result model.CameraLiveTest, stored bool) model.CameraLiveTest {
	s.testMu.Lock()
	if len(s.testResults) >= 2048 {
		s.testResults = map[string]testMemo{}
	}
	s.testResults[tenant+"\x00"+camera] = testMemo{fingerprint: fingerprint(cfg, cred), result: result}
	s.testMu.Unlock()
	if stored {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if current, err := s.store.GetCameraLiveConfig(ctx, tenant, camera); err == nil {
			current.LastTest = &result
			_ = s.store.SaveCameraLiveConfig(ctx, current)
		}
	}
	return result
}

func (s *Service) memo(tenant, camera string) (testMemo, bool) {
	s.testMu.Lock()
	defer s.testMu.Unlock()
	m, ok := s.testResults[tenant+"\x00"+camera]
	return m, ok
}

// fingerprint identifies the connection-relevant part of a configuration.
func fingerprint(cfg model.CameraLiveConfig, cred Credentials) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%t\x00%s\x00%s\x00%s", cfg.AccessMode, cfg.MainStreamURL, cfg.SubStreamURL, cfg.TranscodeMode, cfg.TranscodeProfile, cred.Username, cfg.SourceBFrames, cred.Password, cfg.GBDeviceID, cfg.GBChannelID)
	return hex.EncodeToString(h.Sum(nil))
}
