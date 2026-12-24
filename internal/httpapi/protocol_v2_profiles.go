package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/onboarding"
)

func (s *Server) deviceAccessProfilesV2(w http.ResponseWriter, r *http.Request) {
	tenant := claims(r).TenantID
	items, err := s.engine.Repo.ListDeviceAccessProfiles(r.Context(), tenant)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	productIDs := make([]string, 0, len(items))
	seenProducts := make(map[string]struct{}, len(items))
	for i := range items {
		if items[i].Mode == "listener" && items[i].ProductID != "" {
			if _, ok := seenProducts[items[i].ProductID]; !ok {
				seenProducts[items[i].ProductID] = struct{}{}
				productIDs = append(productIDs, items[i].ProductID)
			}
		}
	}
	bindings := map[string]model.ProductProtocolBinding{}
	if len(productIDs) > 0 {
		if loaded, bindErr := s.engine.Repo.GetProductProtocolBindingsByIDs(r.Context(), tenant, productIDs); bindErr == nil {
			bindings = loaded
		}
	}
	for i := range items {
		if items[i].Mode == "listener" {
			if !items[i].Enabled {
				items[i].RuntimeStatus = "DISABLED"
				items[i].LastError = ""
			} else if runtime, ok := s.protocolListeners.(interface {
				Status(string, string) (string, string, int64)
			}); ok {
				items[i].RuntimeStatus, items[i].LastError, items[i].LastSuccessAt = runtime.Status(items[i].TenantID, items[i].ID)
			}
			if binding, ok := bindings[items[i].ProductID]; ok {
				items[i].ProtocolID, items[i].ProtocolVersion = binding.ProtocolID, binding.Version
			}
		}
	}
	write(w, 200, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) saveDeviceAccessProfileV2(w http.ResponseWriter, r *http.Request) {
	var v model.DeviceAccessProfile
	if decode(w, r, &v) != nil {
		return
	}
	v.TenantID = claims(r).TenantID
	v.Mode = strings.ToLower(strings.TrimSpace(v.Mode))
	v.Network = strings.ToLower(strings.TrimSpace(v.Network))
	if id := r.PathValue("id"); id != "" {
		v.ID = id
	}
	if err := validateAccessProfile(v); err != nil {
		problem(w, 422, err.Error())
		return
	}
	release, err := s.engine.Repo.GetProtocolRelease(r.Context(), v.TenantID, v.ProtocolID, v.ProtocolVersion)
	if err != nil || release.Status != "PUBLISHED" {
		problem(w, 422, "a published protocol release is required")
		return
	}
	if _, err = s.engine.Repo.GetProduct(r.Context(), v.TenantID, v.ProductID); err != nil {
		problem(w, 422, "product not found")
		return
	}
	if !listenerSupports(release, v.Network) {
		problem(w, 422, "请选择支持该 TCP/UDP 网络与 ingress 能力的完整 Go 协议包")
		return
	}
	if v.ConnectionMode != "dial" {
		v.DeviceID = ""
	} else {
		device, e := s.engine.Repo.GetManagedDevice(r.Context(), v.TenantID, v.DeviceID)
		if e != nil || device.ProductID != v.ProductID || device.GatewayID != "" {
			problem(w, 422, "主动连接需要已配置的主设备")
			return
		}
	}
	profiles, listErr := s.engine.Repo.ListDeviceAccessProfiles(r.Context(), "")
	if listErr != nil {
		s.fail(w, r, listErr, "读取接入实例失败")
		return
	}
	for _, other := range profiles {
		if v.ConnectionMode != "dial" && other.ConnectionMode != "dial" && v.Enabled && other.Enabled && other.Mode == "listener" && other.Network == v.Network && other.Port == v.Port && (other.TenantID != v.TenantID || other.ID != v.ID) {
			problem(w, 409, "该监听端口已由另一个接入实例占用")
			return
		}
	}
	if v.ConnectionMode != "dial" && v.Enabled {
		listenerProducts, prodErr := s.engine.Repo.ListListenerProducts(r.Context())
		if prodErr != nil {
			s.fail(w, r, prodErr, "读取产品监听配置失败")
			return
		}
		for _, prod := range listenerProducts {
			if other, ok := prod.ListenerProfile(); ok && other.Enabled && other.Network == v.Network && other.Port == v.Port && (other.TenantID != v.TenantID || other.ID != v.ID) {
				problem(w, 409, "该监听端口已由产品监听配置占用")
				return
			}
		}
	}
	if err := onboarding.ValidateChildProducts(r.Context(), s.engine.Repo, v, release); err != nil {
		problem(w, 422, err.Error())
		return
	}
	binding, err := s.engine.Repo.GetProductProtocolBinding(r.Context(), v.TenantID, v.ProductID)
	if err != nil || binding.ProtocolID != v.ProtocolID || binding.Version != v.ProtocolVersion {
		problem(w, 422, "access profile protocol must match the product's active protocol binding")
		return
	}
	now := time.Now().UnixMilli()
	if old, getErr := s.engine.Repo.GetDeviceAccessProfile(r.Context(), v.TenantID, v.ID); getErr == nil {
		v.CreatedAt = old.CreatedAt
	}
	if v.CreatedAt == 0 {
		v.CreatedAt = now
	}
	v.UpdatedAt = now
	v.RuntimeStatus, v.LastError = "PENDING", ""
	if !v.Enabled {
		v.RuntimeStatus = "DISABLED"
	}
	if err = s.engine.Repo.SaveDeviceAccessProfile(r.Context(), v, model.AccessProfileSaveOptions{GuardTemplate: true}); err != nil {
		if errors.Is(err, model.ErrOnboardingChanged) {
			problem(w, 409, "接入点归属或模板使用情况已变化，请刷新后重试")
			return
		}
		if errors.Is(err, model.ErrBindingChanged) {
			problem(w, 409, "协议绑定或监听端口已改变，请刷新后重新确认")
			return
		}
		s.fail(w, r, err, "")
		return
	}
	s.notifyProtocolsChanged(v.TenantID)
	s.audit(r, "protocol.v2.access.save", "deviceAccessProfile", v.ID, map[string]any{"deviceId": v.DeviceID, "enabled": v.Enabled})
	write(w, 201, v)
}

func (s *Server) testDeviceAccessProfileV2(w http.ResponseWriter, r *http.Request) {
	profile, err := s.engine.Repo.GetDeviceAccessProfile(r.Context(), claims(r).TenantID, r.PathValue("id"))
	if err != nil {
		problem(w, 404, "device access profile not found")
		return
	}
	if profile.Mode == "listener" {
		problem(w, 422, "TCP/UDP 监听请使用设备或协议模拟器发送报文验证")
		return
	}
	problem(w, 422, "旧版 Modbus 轮询接入已移除，请使用 Go 协议包（TCP/UDP 监听或主动连接）")
}

func legacyProtocolShim(release model.ProtocolRelease) model.ProtocolPackage {
	return model.ProtocolPackage{ID: release.ProtocolID + "@" + release.Version, TenantID: release.TenantID, Name: release.ProtocolID + " " + release.Version, Version: release.Version, Protocol: release.ProtocolID, Transport: release.Transport, PayloadFormat: release.PayloadFormat, ParserType: release.ParserType, Status: "PUBLISHED", Description: "Protocol v2 compatibility binding", Config: release.Config, CreatedAt: release.CreatedAt, UpdatedAt: release.PublishedAt}
}

func validateAccessProfile(v model.DeviceAccessProfile) error {
	if err := model.ValidateProtocolAccess(v); err != nil {
		return err
	}
	if v.EdgeNodeID != "" {
		return errors.New("边缘节点功能已移除，请使用中心直接接入")
	}
	if v.Mode != "listener" {
		return errors.New("仅支持 Go 协议包接入模式（listener）")
	}
	return validateListenerProfile(v)
}
