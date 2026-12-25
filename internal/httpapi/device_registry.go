package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iot-platform/internal/logkey"
	"net/http"
	"strings"
	"sync"
	"time"

	"iot-platform/internal/devicescope"
	"iot-platform/internal/metrics"
	"iot-platform/internal/model"
	"iot-platform/internal/onboarding"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
)

func (s *Server) deviceRegistry(w http.ResponseWriter, r *http.Request) {
	tenantID := claims(r).TenantID
	pagination := parseListPagination(r)
	filter, err := s.deviceFilter(r.Context(), tenantID, r.URL.Query())
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	// The scope-aware repository filters limited users before totals and pagination.
	items, total, err := s.engine.Repo.ListManagedDevicesFiltered(r.Context(), filter, pagination.PageSize, pagination.Offset)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	deviceIDs := make([]string, 0, len(items))
	productIDs := make([]string, 0, len(items))
	gatewaySet := make(map[string]struct{})
	gatewayIDs := make([]string, 0)
	for _, item := range items {
		deviceIDs = append(deviceIDs, item.ID)
		productIDs = append(productIDs, item.ProductID)
		if item.GatewayID != "" {
			if _, seen := gatewaySet[item.GatewayID]; !seen {
				gatewaySet[item.GatewayID] = struct{}{}
				gatewayIDs = append(gatewayIDs, item.GatewayID)
			}
		}
	}
	var (
		childCounts    map[string]int
		childErr       error
		products       map[string]model.Product
		states         map[string]model.DeviceState
		parents        = map[string]map[string]string{}
		parentDisabled = map[string]bool{}
		wg             sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		childCounts, childErr = s.engine.Repo.CountManagedDeviceChildren(r.Context(), tenantID, deviceIDs)
	}()
	go func() {
		defer wg.Done()
		var prodErr error
		products, prodErr = s.engine.Repo.GetProductsByIDs(r.Context(), tenantID, productIDs)
		if prodErr != nil {
			products = map[string]model.Product{}
			for _, id := range productIDs {
				if product, getErr := s.engine.Repo.GetProduct(r.Context(), tenantID, id); getErr == nil {
					products[id] = product
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		var stErr error
		states, stErr = s.engine.Repo.GetDeviceStatesByIDs(r.Context(), tenantID, deviceIDs)
		if stErr != nil {
			states = map[string]model.DeviceState{}
			for _, id := range deviceIDs {
				if state, getErr := s.engine.Repo.GetDeviceState(r.Context(), tenantID, id); getErr == nil {
					states[id] = state
				}
			}
		}
	}()
	if len(gatewayIDs) > 0 {
		// Parents may be on another page; batch-resolve their names within the caller's scope.
		wg.Add(1)
		go func() {
			defer wg.Done()
			gwItems, _, gwErr := s.engine.Repo.ListManagedDevicesFiltered(r.Context(), ports.DeviceFilter{
				TenantID:        tenantID,
				RestrictDevices: true,
				DeviceIDs:       gatewayIDs,
			}, len(gatewayIDs), 0)
			if gwErr == nil {
				for _, parent := range gwItems {
					parents[parent.ID] = map[string]string{"id": parent.ID, "name": parent.Name}
					if strings.EqualFold(parent.Status, "DISABLED") {
						parentDisabled[parent.ID] = true
					}
				}
			} else {
				for _, gwID := range gatewayIDs {
					if parent, getErr := s.engine.Repo.GetManagedDevice(r.Context(), tenantID, gwID); getErr == nil {
						parents[gwID] = map[string]string{"id": parent.ID, "name": parent.Name}
						if strings.EqualFold(parent.Status, "DISABLED") {
							parentDisabled[gwID] = true
						}
					}
				}
			}
		}()
	}
	wg.Wait()
	if childErr != nil {
		s.fail(w, r, childErr, "")
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, v := range items {
		product := products[v.ProductID]
		row := map[string]any{"device": v.Public(product), "childCount": childCounts[v.ID], "credentialSupported": v.UsesPlatformCredentials(product)}
		if parent := parents[v.GatewayID]; parent != nil {
			row["parent"] = parent
		}
		state, hasState := states[v.ID]
		if state, ok := normalizeDisabledRuntimeState(v, parentDisabled[v.GatewayID], state, hasState); ok {
			row["runtimeState"] = state
		}
		out = append(out, row)
	}
	writeList(w, 200, out, total, pagination, nil)
}

func normalizeDisabledRuntimeState(dev model.ManagedDevice, parentDisabled bool, state model.DeviceState, hasState bool) (model.DeviceState, bool) {
	if !strings.EqualFold(dev.Status, "DISABLED") && !parentDisabled {
		return state, hasState
	}
	if !hasState {
		state = model.DeviceState{
			TenantID:  dev.TenantID,
			ProductID: dev.ProductID,
			DeviceID:  dev.ID,
		}
	}
	state.BusinessStatus = "OFFLINE"
	state.ConnectionStatus = "DISCONNECTED"
	state.DataStatus = "SILENT"
	state.StatusSource = "DEVICE_DISABLED"
	if parentDisabled && !strings.EqualFold(dev.Status, "DISABLED") {
		state.Reason = "所属主设备已停用"
	} else if state.Reason == "" || state.Reason == "存在活动告警" {
		state.Reason = "设备已停用"
	}
	return state, true
}

const maxBatchDeviceOps = 100

func (s *Server) batchDeviceOperations(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action             string   `json:"action"`
		DeviceIDs          []string `json:"deviceIds"`
		MaintenanceMinutes int      `json:"maintenanceMinutes,omitempty"`
		MaintenanceReason  string   `json:"maintenanceReason,omitempty"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "enable", "disable", "maintenance", "delete":
	default:
		problem(w, http.StatusUnprocessableEntity, "批量操作仅支持 enable、disable、maintenance 或 delete")
		return
	}
	if action == "delete" {
		if !requestAllows(r, "DELETE", "/api/v1/device-registry/:id") {
			problem(w, http.StatusForbidden, "无权批量删除设备")
			return
		}
	} else if !requestAllows(r, "PUT", "/api/v1/device-registry/:id") {
		problem(w, http.StatusForbidden, "无权批量编辑设备")
		return
	}
	if action == "maintenance" && (in.MaintenanceMinutes < 0 || in.MaintenanceMinutes > 365*24*60) {
		problem(w, http.StatusUnprocessableEntity, "维护时长须在 0 至 525600 分钟之间")
		return
	}
	seen := make(map[string]struct{}, len(in.DeviceIDs))
	ids := make([]string, 0, len(in.DeviceIDs))
	for _, raw := range in.DeviceIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		problem(w, http.StatusUnprocessableEntity, "请至少选择一台设备")
		return
	}
	if len(ids) > maxBatchDeviceOps {
		problem(w, http.StatusUnprocessableEntity, "单次批量操作最多支持 100 台设备")
		return
	}
	type batchDeviceError struct {
		DeviceID string `json:"deviceId"`
		Error    string `json:"error"`
	}
	tenantID := claims(r).TenantID
	now := time.Now().UnixMilli()
	succeeded := 0
	errs := make([]batchDeviceError, 0)
	for _, devID := range ids {
		if !devicescope.Allowed(r.Context(), tenantID, devID) {
			errs = append(errs, batchDeviceError{DeviceID: devID, Error: "无权操作该设备"})
			continue
		}
		var opErr error
		switch action {
		case "enable", "disable":
			dev, err := s.engine.Repo.GetManagedDevice(r.Context(), tenantID, devID)
			if err != nil {
				opErr = err
				break
			}
			if action == "enable" {
				dev.Status = "ENABLED"
			} else {
				dev.Status = "DISABLED"
			}
			dev.UpdatedAt = now
			opErr = s.engine.Repo.SaveManagedDevice(r.Context(), dev)
			if opErr == nil && action == "disable" {
				if stateErr := s.engine.MarkGatewayAndChildrenDisabled(r.Context(), dev); stateErr != nil {
					s.log.ErrorContext(r.Context(), "mark disabled device offline failed", logkey.Device, dev.ID, "error", stateErr)
				}
			}
		case "maintenance":
			dev, err := s.engine.Repo.GetManagedDevice(r.Context(), tenantID, devID)
			if err != nil {
				opErr = err
				break
			}
			prevUntil := dev.MaintenanceUntil
			if in.MaintenanceMinutes > 0 {
				dev.MaintenanceUntil = now + int64(in.MaintenanceMinutes)*60*1000
				dev.MaintenanceReason = strings.TrimSpace(in.MaintenanceReason)
			} else {
				dev.MaintenanceUntil = 0
				dev.MaintenanceReason = ""
			}
			dev.UpdatedAt = now
			opErr = s.engine.Repo.SaveManagedDevice(r.Context(), dev)
			if opErr == nil && dev.MaintenanceUntil != prevUntil {
				if _, timingErr := s.engine.ApplyDeviceTiming(r.Context(), tenantID, dev.ProductID, dev.ID); timingErr != nil {
					s.log.ErrorContext(r.Context(), "apply device reporting timing failed", logkey.Device, dev.ID, "error", timingErr)
				}
			}
		case "delete":
			opErr = s.engine.Repo.DeleteResource(r.Context(), tenantID, "device", devID)
		}
		if opErr != nil {
			errs = append(errs, batchDeviceError{DeviceID: devID, Error: opErr.Error()})
			continue
		}
		succeeded++
	}
	s.audit(r, "device.batch."+action, "device", "batch", map[string]any{
		"action":    action,
		"total":     len(ids),
		"succeeded": succeeded,
		"failed":    len(errs),
	})
	write(w, http.StatusOK, map[string]any{
		"succeeded": succeeded,
		"failed":    len(errs),
		"errors":    errs,
	})
}

func (s *Server) saveManagedDevice(w http.ResponseWriter, r *http.Request) {
	// An embedded ManagedDevice would promote UnmarshalJSON and silently ignore
	// Trial. Decode the method-free alias, then normalize its historical tags.
	type deviceFields model.ManagedDevice
	var input struct {
		deviceFields
		Trial bool `json:"trial,omitempty"`
	}
	if decode(w, r, &input) != nil {
		return
	}
	v := model.ManagedDevice(input.deviceFields)
	v.NormalizeConnectionTags()
	c := claims(r)
	v.TenantID = c.TenantID
	if id := r.PathValue("id"); id != "" {
		v.ID = id
	}
	saved, err := s.onboarding.SaveDevice(r.Context(), v)
	if err != nil {
		s.fail(w, r, err, "保存设备失败")
		return
	}
	v = saved.Device
	if saved.Created {
		s.enrollCompatibleDevice(w, r, v, saved.Product, input.Trial, "device.save")
		return
	}
	if v.Status == "DISABLED" {
		if stateErr := s.engine.MarkGatewayAndChildrenDisabled(r.Context(), v); stateErr != nil {
			s.log.ErrorContext(r.Context(), "mark disabled device offline failed", logkey.Device, v.ID, "error", stateErr)
		}
	}
	if saved.TimingChanged {
		if _, err := s.engine.ApplyDeviceTiming(r.Context(), c.TenantID, v.ProductID, v.ID); err != nil {
			s.log.ErrorContext(r.Context(), "apply device reporting timing failed", logkey.Device, v.ID, "error", err)
		}
	}
	s.audit(r, "device.save", "device", v.ID, map[string]any{"productId": v.ProductID, "status": v.Status})
	write(w, 201, map[string]any{"device": v.Public(saved.Product)})
}

func (s *Server) registerDiscoveredDevice(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Trial              bool   `json:"trial,omitempty"`
		ConnectorProfileID string `json:"connectorProfileId,omitempty"`
	}
	// Discovery confirmation historically accepted an empty body.
	if r.Body != nil && r.ContentLength != 0 {
		if decode(w, r, &input) != nil {
			return
		}
	}
	c := claims(r)
	id := r.PathValue("id")
	if _, err := s.engine.Repo.GetManagedDevice(r.Context(), c.TenantID, id); err == nil {
		problem(w, 409, "device is already registered")
		return
	} else if !errors.Is(err, model.ErrNotFound) {
		s.fail(w, r, err, "读取设备登记信息失败")
		return
	}
	state, err := s.engine.Repo.GetDeviceState(r.Context(), c.TenantID, id)
	if err != nil {
		problem(w, 404, "discovered device not found")
		return
	}
	product, err := s.engine.Repo.GetProduct(r.Context(), c.TenantID, state.ProductID)
	if err != nil {
		problem(w, 422, "register its product before registering this device")
		return
	}
	device := model.ManagedDevice{ID: id, TenantID: c.TenantID, ProductID: state.ProductID, Name: "发现设备 " + id, Status: "ENABLED", ConnectorProfileID: input.ConnectorProfileID}
	s.enrollCompatibleDevice(w, r, device, product, input.Trial, "device.discovery.register")
}

func (s *Server) rotateDeviceCredential(w http.ResponseWriter, r *http.Request) {
	if !s.operationDevice(w, r) {
		return
	}
	c, v, e := s.onboarding.ChangeCredential(r.Context(), claims(r).TenantID, r.PathValue("id"), true)
	if e != nil {
		status := http.StatusInternalServerError
		if errors.Is(e, onboarding.ErrCredentialUnsupported) {
			status = http.StatusUnprocessableEntity
		}
		problem(w, status, e.Error())
		return
	}
	s.audit(r, "device.credential.rotate", "device", r.PathValue("id"), nil)
	write(w, 200, map[string]any{"deviceId": r.PathValue("id"), "credential": c, "revocation": v})
}

func (s *Server) debugDeviceIngest(w http.ResponseWriter, r *http.Request) {
	// 接入测试报文仍走正常归档与解析链路；设备归属从当前租户的登记记录确定。
	c := claims(r)
	v, err := s.engine.Repo.GetManagedDevice(r.Context(), c.TenantID, r.PathValue("id"))
	if err != nil {
		problem(w, 404, "device not found")
		return
	}
	var raw model.RawMessage
	if decode(w, r, &raw) != nil {
		return
	}
	if err = s.prepareManagedRaw(r.Context(), &raw, v); err != nil {
		problem(w, 422, err.Error())
		return
	}
	idx, created, err := s.engine.IngestRaw(r.Context(), raw)
	if ingestBusy(w, err) {
		return
	}
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	s.audit(r, "device.debug.ingest", "device", v.ID, map[string]any{"messageId": idx.MessageID})
	write(w, map[bool]int{true: 201, false: 200}[created], map[string]any{"created": created, "archive": idx})
}

func (s *Server) deviceIngest(w http.ResponseWriter, r *http.Request) {
	accessKey, secret := r.Header.Get("X-Device-Key"), r.Header.Get("X-Device-Secret")
	v, err := s.onboarding.Authenticate(r.Context(), accessKey, secret)
	if deviceAuthUnavailable(w, err) {
		return
	}
	if err != nil || v.ID != r.PathValue("deviceId") {
		problem(w, 401, "invalid or disabled device credential")
		return
	}
	if tenantID := r.Header.Get("X-Tenant-ID"); tenantID != "" && tenantID != v.TenantID {
		problem(w, 401, "invalid or disabled device credential")
		return
	}
	if !s.onboarding.Allow(v.TenantID + "\x00" + v.ID) {
		w.Header().Set("Retry-After", "1")
		problem(w, http.StatusTooManyRequests, "device report rate limit exceeded")
		return
	}
	body, readErr := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
	if readErr != nil || len(body) == 0 || len(body) > 1<<20 {
		problem(w, 400, "invalid request body")
		return
	}
	raw, parseErr := decodeDeviceIngestBody(body, r.Header.Get("X-Message-ID"))
	if parseErr != nil {
		problem(w, 400, parseErr.Error())
		return
	}
	if err = s.prepareManagedRaw(r.Context(), &raw, v); err != nil {
		problem(w, 422, err.Error())
		return
	}
	// Credential-authenticated reports are field evidence; keep gateway source for child reports.
	if raw.Source != "gateway" {
		raw.Source = "device-http"
	}
	idx, created, err := s.engine.IngestRaw(r.Context(), raw)
	if ingestBusy(w, err) {
		return
	}
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	write(w, map[bool]int{true: 201, false: 200}[created], map[string]any{"created": created, "messageId": idx.MessageID, "receivedAt": idx.ReceivedAt})
}

// decodeDeviceIngestBody accepts either a RawMessage JSON envelope (with a
// top-level "payload" field plus envelope fields) or a raw device business
// payload (JSON or text/hex) for Plan A HTTP protocol packages.
func decodeDeviceIngestBody(body []byte, headerMsgID string) (model.RawMessage, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return model.RawMessage{}, fmt.Errorf("empty body")
	}
	if trimmed[0] == '{' && json.Valid(trimmed) {
		var probe map[string]json.RawMessage
		if json.Unmarshal(trimmed, &probe) == nil {
			_, hasPayload := probe["payload"]
			_, hasMessageID := probe["messageId"]
			_, hasReceivedAt := probe["receivedAt"]
			_, hasDeviceID := probe["deviceId"]
			if hasPayload && (hasMessageID || hasReceivedAt || hasDeviceID) {
				var raw model.RawMessage
				if err := json.Unmarshal(trimmed, &raw); err != nil {
					return model.RawMessage{}, fmt.Errorf("invalid raw message json: %w", err)
				}
				return raw, nil
			}
		}
	}
	var raw model.RawMessage
	raw.MessageID = strings.TrimSpace(headerMsgID)
	if json.Valid(trimmed) {
		raw.Payload = append(json.RawMessage(nil), trimmed...)
	} else {
		raw.Payload, _ = json.Marshal(string(body))
	}
	return raw, nil
}

func (s *Server) prepareManagedRaw(ctx context.Context, raw *model.RawMessage, device model.ManagedDevice) error {
	targetProductID := device.ProductID
	if raw.DeviceID != "" && raw.DeviceID != device.ID {
		if raw.ProductID == "" {
			return fmt.Errorf("child productId is required")
		}
		raw.GatewayID = device.ID
		targetProductID = raw.ProductID
		raw.Source = "gateway"
	} else {
		raw.DeviceID = device.ID
		raw.GatewayID = ""
		raw.Source = "managed-device"
	}
	product, err := s.engine.Repo.GetProduct(ctx, device.TenantID, targetProductID)
	if err != nil || product.Status != "ENABLED" {
		return fmt.Errorf("product is not enabled")
	}
	var protocolID, transport, payloadFormat string
	isGoProtocol := false
	if binding, bindErr := s.engine.Repo.GetProductProtocolBinding(ctx, device.TenantID, product.ID); bindErr == nil && binding.ProtocolID != "" && binding.Version != "" {
		if rel, relErr := s.engine.Repo.GetProtocolRelease(ctx, device.TenantID, binding.ProtocolID, binding.Version); relErr == nil && rel.Status == "PUBLISHED" {
			protocolID, transport, payloadFormat = rel.ProtocolID, rel.Transport, rel.PayloadFormat
			isGoProtocol = rel.ParserType == parser.GoProtocolParserName
		}
	}
	if protocolID == "" && (product.ProtocolPackageID == onboarding.StandardPackageID || product.ProtocolPackageID == parser.StandardProtocolID) {
		protocolID, transport, payloadFormat = parser.StandardProtocolID, product.Transport, "json"
	}
	if protocolID == "" {
		pkg, pkgErr := s.engine.Repo.GetProtocolPackage(ctx, device.TenantID, product.ProtocolPackageID)
		if pkgErr != nil || pkg.Status != "PUBLISHED" {
			return fmt.Errorf("protocol package is not published")
		}
		protocolID, transport, payloadFormat = pkg.Protocol, pkg.Transport, pkg.PayloadFormat
		isGoProtocol = pkg.ParserType == parser.GoProtocolParserName
	}
	if !isGoProtocol && raw.Source != "gateway" && (device.Connector == "HTTP" || device.Connector == "MQTT") {
		return fmt.Errorf("standard devices must use the authenticated standard ingress endpoint")
	}
	raw.TenantID, raw.ProductID = device.TenantID, product.ID
	raw.Protocol, raw.Transport, raw.PayloadFormat = protocolID, transport, payloadFormat
	if raw.Transport == "" {
		raw.Transport = "HTTP"
	}
	if raw.PayloadFormat == "" {
		raw.PayloadFormat = "json"
	}
	return nil
}

func (s *Server) ingestRaw(w http.ResponseWriter, r *http.Request) {
	var v model.RawMessage
	if decode(w, r, &v) != nil {
		return
	}
	c := claims(r)
	v.TenantID = tenant(c, v.TenantID)
	start := time.Now()
	idx, created, err := s.engine.IngestRaw(r.Context(), v)
	s.metrics.ObserveIn("raw_archive_duration_seconds", metrics.RequestBuckets, time.Since(start).Seconds())
	if ingestBusy(w, err) {
		return
	}
	if err != nil {
		s.metrics.Inc("raw_archive_failed_total")
		problem(w, 422, err.Error())
		return
	}
	write(w, map[bool]int{true: 201, false: 200}[created], map[string]any{"created": created, "archive": idx})
}

// ingestBusy answers 429 with Retry-After while ingest is paused by backpressure.
func ingestBusy(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, model.ErrBackpressure) {
		return false
	}
	w.Header().Set("Retry-After", "15")
	problem(w, http.StatusTooManyRequests, err.Error())
	return true
}

// deviceAuthUnavailable answers 503 when credentials could not be checked, so a
// repository failure is not reported to the device as a revoked credential.
func deviceAuthUnavailable(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, onboarding.ErrUnavailable) {
		return false
	}
	w.Header().Set("Retry-After", "5")
	problem(w, http.StatusServiceUnavailable, "device credential check temporarily unavailable")
	return true
}

func newDeviceCredential() model.DeviceCredential {
	return model.DeviceCredential{AccessKey: "dk_" + randomHex(8), Secret: "ds_" + randomHex(18)}
}

func secretHash(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}
