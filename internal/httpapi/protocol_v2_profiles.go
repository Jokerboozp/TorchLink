package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/onboarding"
	"iot-platform/internal/protocolruntime"
)

// Existing Modbus releases remain readable; new specialized protocols use Go packages.
func (s *Server) importModbusTCPV2(w http.ResponseWriter, r *http.Request) {
	problem(w, 422, "新增 Modbus 协议请将点表和解析逻辑放入 Go 源码包上传；旧采集实例继续运行")
}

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
	product, err := s.engine.Repo.GetProduct(r.Context(), v.TenantID, v.ProductID)
	if err != nil {
		problem(w, 422, "product not found")
		return
	}
	if v.Mode == "listener" {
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
	} else {
		if (v.WireFormat == "rtu_over_tcp") != (release.Transport == "MODBUS_RTU") {
			problem(w, 422, "serial profile and release transport must match")
			return
		}
		device, err := s.engine.Repo.GetManagedDevice(r.Context(), v.TenantID, v.DeviceID)
		if err != nil || device.ProductID != product.ID {
			problem(w, 422, "device not found or does not belong to product")
			return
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
			problem(w, 409, "接入点归属或模板使用情况已变化；已有设备的公共连接请在模板准备流程中进行隔离验证和应用")
			return
		}
		if errors.Is(err, model.ErrBindingChanged) {
			problem(w, 409, "协议绑定或监听端口已改变，请刷新后重新确认")
			return
		}
		s.fail(w, r, err, "")
		return
	}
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
	release, err := s.engine.Repo.GetProtocolRelease(r.Context(), profile.TenantID, profile.ProtocolID, profile.ProtocolVersion)
	if err != nil {
		problem(w, 422, "protocol release not found")
		return
	}
	if err := validateAccessProfile(profile); err != nil {
		problem(w, 422, err.Error())
		return
	}
	blocks, err := releaseBlocksForAPI(release)
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	ctx, cancel := contextWithMaximum(r, 10*time.Second)
	defer cancel()
	raws, err := protocolruntime.ReadModbusTCPWithPolicy(ctx, profile, release, blocks[:1], s.cfg.ModbusAllowedCIDRs)
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	message, err := s.engine.Parsers.ParseWithConfig(release.ParserType, release.Config, raws[0])
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	write(w, 200, map[string]any{"request": raws[0].Metadata, "response": raws[0].Payload, "standardMessage": message})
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
	if v.Mode == "listener" {
		return validateListenerProfile(v)
	}
	if v.Mode != "" && v.Mode != "poll" {
		return errors.New("不支持的设备接入模式")
	}
	if v.Network != "" && v.Network != "tcp" {
		return errors.New("中心轮询仅支持 Modbus TCP")
	}
	if v.ID == "" || v.DeviceID == "" || v.ProductID == "" || v.ProtocolID == "" || v.ProtocolVersion == "" || v.Host == "" {
		return errors.New("id, deviceId, productId, protocolId, protocolVersion and host are required")
	}
	if v.Port <= 0 || v.Port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	if v.UnitID < 0 || v.UnitID > 255 {
		return errors.New("unitId must be between 0 and 255")
	}
	if v.TimeoutMs <= 0 || v.TimeoutMs > 30000 {
		return errors.New("timeoutMs must be between 1 and 30000")
	}
	if v.Retries < 0 || v.Retries > 5 {
		return errors.New("retries must be between 0 and 5")
	}
	return nil
}

func releaseBlocksForAPI(release model.ProtocolRelease) ([]model.ModbusReadBlock, error) {
	b, err := json.Marshal(release.Config["blocks"])
	if err != nil {
		return nil, err
	}
	var blocks []model.ModbusReadBlock
	if err = json.Unmarshal(b, &blocks); err != nil {
		return nil, err
	}
	if len(blocks) == 0 {
		return nil, errors.New("release does not contain collection blocks")
	}
	return blocks, nil
}
