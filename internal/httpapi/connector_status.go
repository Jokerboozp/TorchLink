package httpapi

import (
	"context"
	"fmt"
	"iot-platform/internal/core"
	"iot-platform/internal/devicescope"
	"iot-platform/internal/model"
	"iot-platform/internal/onboarding"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
	"iot-platform/internal/protocolworker"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type listenerSnapshot interface {
	Status(string, string) (string, string, int64)
	Sessions(string, string) []map[string]any
}

// Match only explicit configuration or an identified session, never product alone.
func deviceUsesProfile(d model.ManagedDevice, p model.DeviceAccessProfile, sessions []map[string]any) bool {
	if d.TenantID == p.TenantID && d.GatewayID != "" && d.ConnectorProfileID == p.ID {
		return true
	}
	if d.TenantID != p.TenantID || d.ProductID != p.ProductID {
		return false
	}
	if d.ConnectorProfileID == p.ID || p.DeviceID == d.ID || d.ConnectorProfileID == "" && p.ID == model.ProductListenerID(d.ProductID) {
		return true
	}
	for _, session := range sessions {
		if session["deviceId"] == d.ID {
			return true
		}
	}
	return false
}

func (s *Server) profileSnapshot(tenant string, p model.DeviceAccessProfile) (model.DeviceAccessProfile, []map[string]any) {
	sessions := []map[string]any{}
	if p.Mode == "listener" && p.EdgeNodeID == "" {
		if runtime, ok := s.protocolListeners.(listenerSnapshot); ok {
			status, message, last := runtime.Status(tenant, p.ID)
			p.RuntimeStatus, p.LastError = status, message
			if status == "LISTENING" || status == "CONNECTED" {
				p.LastSuccessAt = max(p.LastSuccessAt, last)
			}
			sessions = runtime.Sessions(tenant, p.ID)
		}
	}
	if p.EdgeNodeID != "" {
		p.RuntimeStatus, p.LastError = "UNSUPPORTED", "边缘节点功能已移除，旧现场任务不会在中心执行"
		sessions = []map[string]any{}
	}
	if !p.Enabled {
		p.RuntimeStatus = "DISABLED"
	}
	return p, sessions
}

func (s *Server) connectorStatus(w http.ResponseWriter, r *http.Request) {
	tenant := claims(r).TenantID
	var profiles []model.DeviceAccessProfile
	if !devicescope.Limited(r.Context()) {
		var err error
		profiles, err = s.engine.Repo.ListDeviceAccessProfiles(r.Context(), tenant)
		if err != nil {
			s.fail(w, r, err, "")
			return
		}
		if products, prodErr := s.engine.Repo.ListProducts(r.Context(), tenant); prodErr == nil {
			for _, prod := range products {
				if lp, ok := prod.ListenerProfile(); ok {
					profiles = append(profiles, lp)
				}
			}
		}
	}
	items := []map[string]any{}
	devices, err := s.engine.Repo.ListManagedDevices(r.Context(), tenant)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	sort.SliceStable(devices, func(i, j int) bool {
		if devices[i].CreatedAt == devices[j].CreatedAt {
			return devices[i].ID < devices[j].ID
		}
		return devices[i].CreatedAt > devices[j].CreatedAt
	})
	for _, p := range profiles {
		p, sessions := s.profileSnapshot(tenant, p)
		kind := profileTransport(p)
		recent := []map[string]any{}
		for _, d := range devices {
			if deviceUsesProfile(d, p, sessions) && len(recent) < 20 {
				recent = append(recent, map[string]any{"deviceId": d.ID, "name": d.Name, "createdAt": d.CreatedAt})
			}
		}
		items = append(items, map[string]any{"type": kind, "profile": p, "sessions": sessions, "recentDevices": recent})
	}
	for _, d := range devices {
		if d.Connector == "MQTT" || d.Connector == "HTTP" {
			items = append(items, map[string]any{"type": d.Connector, "deviceId": d.ID, "profile": nil, "sessions": []any{}})
		}
	}
	write(w, 200, map[string]any{"items": items})
}
func (s *Server) deviceConnection(w http.ResponseWriter, r *http.Request) {
	tenant := claims(r).TenantID
	d, err := s.engine.Repo.GetManagedDevice(r.Context(), tenant, r.PathValue("id"))
	if err != nil {
		problem(w, 404, "device not found")
		return
	}
	ctx := r.Context()
	var (
		p           model.Product
		productErr  error
		state       model.DeviceState
		latest      model.StandardMessage
		properties  []model.StandardMessage
		propErr     error
		all         []model.DeviceAccessProfile
		allErr      error
		alarms      []model.Alarm
		alarmErr    error
		revocations []model.CredentialRevocation
		revErr      error
		wg          sync.WaitGroup
	)
	limited := devicescope.Limited(ctx)
	wg.Add(6)
	go func() {
		defer wg.Done()
		p, productErr = s.engine.Repo.GetProduct(ctx, tenant, d.ProductID)
	}()
	go func() {
		defer wg.Done()
		state, _ = s.engine.Repo.GetDeviceState(ctx, tenant, d.ID)
	}()
	go func() {
		defer wg.Done()
		latest, _ = s.engine.Repo.GetLatestMessage(ctx, tenant, d.ID)
	}()
	go func() {
		defer wg.Done()
		properties, _, propErr = s.engine.Repo.ListDeviceMessages(ctx, tenant, d.ID, model.PropertyReport, 1, 0)
	}()
	go func() {
		defer wg.Done()
		alarms, alarmErr = s.engine.Repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: tenant, DeviceID: d.ID, Limit: 5})
	}()
	go func() {
		defer wg.Done()
		revocations, revErr = s.engine.Repo.ListCredentialRevocations(ctx, tenant, d.ID, false)
	}()
	if !limited {
		wg.Add(1)
		go func() {
			defer wg.Done()
			all, allErr = s.engine.Repo.ListDeviceAccessProfiles(ctx, tenant)
		}()
	}
	wg.Wait()
	if propErr != nil {
		s.fail(w, r, propErr, "")
		return
	}
	if allErr != nil {
		s.fail(w, r, allErr, "")
		return
	}
	if alarmErr != nil {
		s.fail(w, r, alarmErr, "")
		return
	}
	if revErr != nil {
		s.fail(w, r, revErr, "")
		return
	}
	isChild := d.IsChild()
	var profile *model.DeviceAccessProfile
	if !limited {
		if listener, ok := p.ListenerProfile(); ok {
			all = append(all, listener)
		}
	}
	candidates := []model.DeviceAccessProfile{}
	byProfile := map[string][]map[string]any{}
	for _, candidate := range all {
		candidate, live := s.profileSnapshot(tenant, candidate)
		if !deviceUsesProfile(d, candidate, live) {
			continue
		}
		candidates = append(candidates, candidate)
		for _, session := range live {
			if session["deviceId"] != d.ID && (d.GatewayID == "" || session["deviceId"] != d.GatewayID) {
				continue
			}
			copy := map[string]any{"profileId": candidate.ID}
			for key, value := range session {
				copy[key] = value
			}
			byProfile[candidate.ID] = append(byProfile[candidate.ID], copy)
		}
	}
	requestedProfileID := r.URL.Query().Get("profileId")
	selected := requestedProfileID
	if selected == "" {
		for _, candidate := range candidates {
			if candidate.ID == d.ConnectorProfileID {
				selected = candidate.ID
				break
			}
		}
	}
	for _, candidate := range candidates {
		if candidate.ID == selected || (selected == "" && len(candidates) == 1) {
			v := candidate
			profile = &v
			break
		}
	}
	if requestedProfileID != "" && profile == nil {
		problem(w, 422, "接入实例不属于该设备")
		return
	}
	sessions := []map[string]any{}
	for _, candidate := range candidates {
		if profile == nil || profile.ID == candidate.ID {
			sessions = append(sessions, byProfile[candidate.ID]...)
		}
	}
	kind := d.Connector
	if kind == "" && profile != nil {
		kind = profileTransport(*profile)
	}
	protocolID, version := "", ""
	bindingRevision := int64(0)
	if d.Connector == "HTTP" || d.Connector == "MQTT" {
		protocolID, version = parser.StandardProtocolID, "1.0.0"
	} else if binding, e := s.engine.Repo.GetProductProtocolBinding(ctx, tenant, d.ProductID); e == nil {
		protocolID, version = binding.ProtocolID, binding.Version
		bindingRevision = binding.UpdatedAt
	} else if profile != nil {
		protocolID, version = profile.ProtocolID, profile.ProtocolVersion
	}
	// A check starts at a caller-selected observation time, but never predates the
	// saved device and selected connection revisions. The ordinary detail view
	// continues to show the latest historical result when since is omitted.
	since := int64(0)
	if value := r.URL.Query().Get("since"); value != "" {
		parsed, parseErr := strconv.ParseInt(value, 10, 64)
		if parseErr != nil || parsed < 1 || parsed > time.Now().Add(time.Minute).UnixMilli() {
			problem(w, 422, "检测开始时间无效")
			return
		}
		since = max(parsed, d.UpdatedAt, p.UpdatedAt, bindingRevision)
		if profile != nil {
			since = max(since, profile.UpdatedAt)
		}
	}
	ingest, selectedRaw, err := s.evaluateDeviceIngestEvidence(ctx, tenant, d, p, profile, protocolID, version, since)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	var parent any
	var parentGateway *model.ManagedDevice
	if !devicescope.Allowed(ctx, tenant, d.GatewayID) {
		d.GatewayID = ""
	}
	if d.GatewayID != "" {
		if gateway, e := s.engine.Repo.GetManagedDevice(ctx, tenant, d.GatewayID); e == nil {
			parentGateway = &gateway
			parent = map[string]any{"id": gateway.ID, "name": gateway.Name}
		}
	}
	release, _ := s.engine.Repo.GetProtocolRelease(ctx, tenant, protocolID, version)
	canCommand := protocolworker.HasCapability(release, "encode") && (profile == nil || profile.EdgeNodeID == "")
	if d.GatewayID != "" {
		canCommand = canCommand && profile != nil
		if profile != nil {
			binding, e := s.engine.Repo.GetProductProtocolBinding(ctx, tenant, profile.ProductID)
			if e != nil {
				canCommand = false
			} else {
				outer, e := s.engine.Repo.GetProtocolRelease(ctx, tenant, binding.ProtocolID, binding.Version)
				canCommand = canCommand && e == nil && protocolworker.HasCapability(outer, "encode")
			}
		}
	}

	diagnosis := s.connectionDiagnosis(ctx, tenant, d, p, productErr == nil, isChild, parentGateway, profile, ingest, selectedRaw)
	write(w, 200, map[string]any{"diagnosis": diagnosis, "parent": parent, "accessInfo": s.deviceAccessInfo(d, p), "ingest": ingest, "recentAlarms": alarms, "revocations": revocations, "mqttCommandAvailable": d.Connector == "MQTT" && s.onboarding.PublishCommand != nil, "device": d.Public(p), "product": p, "connector": kind, "protocolId": protocolID, "protocolVersion": version, "canCommand": canCommand, "profile": profile, "profiles": candidates, "connection": state, "sessions": sessions, "latest": latest, "latestProperties": properties, "credentialSupported": d.UsesPlatformCredentials(p), "credentialEnabled": d.UsesPlatformCredentials(p) && d.SecretHash != ""})
}

func (s *Server) loadStandardsByRawIndexes(ctx context.Context, tenant string, indexes []model.RawArchiveIndex) map[string]model.StandardMessage {
	if len(indexes) == 0 {
		return map[string]model.StandardMessage{}
	}
	rawIDs := make([]string, len(indexes))
	for i := range indexes {
		rawIDs[i] = indexes[i].MessageID
	}
	if loaded, err := s.engine.Repo.GetStandardMessagesByRawIDs(ctx, tenant, rawIDs); err == nil {
		return loaded
	}
	return map[string]model.StandardMessage{}
}

func (s *Server) evaluateDeviceIngestEvidence(ctx context.Context, tenant string, d model.ManagedDevice, p model.Product, profile *model.DeviceAccessProfile, protocolID, version string, since int64) (map[string]any, *model.RawArchiveIndex, error) {
	indexes, err := s.engine.Repo.ListRawIndexes(ctx, ports.RawFilter{TenantID: tenant, DeviceID: d.ID, Start: since, Limit: 30})
	if err != nil {
		return nil, nil, err
	}
	ingest := map[string]any{"configurationSaved": true, "rawReceived": false, "parsed": false, "stage": "WAITING_FOR_DATA", "since": since, "recentCount": 0, "simulationCount": 0, "continuouslyUpdating": false}
	standards := s.loadStandardsByRawIndexes(ctx, tenant, indexes)

	var selectedRaw *model.RawArchiveIndex
	validCount, parsedCount, simulationCount := 0, 0, 0
	for i := range indexes {
		idx := &indexes[i]
		raw, rawErr := s.engine.GetRaw(ctx, *idx)
		if rawErr != nil || raw.TenantID != tenant || raw.ProductID != d.ProductID || raw.DeviceID != d.ID {
			continue
		}
		// Debug, sample, replay and arbitrary management ingress are not field evidence.
		if raw.Source == "managed-device" || raw.Source == "gateway" {
			simulationCount++
			continue
		}
		if !fieldSource(raw.Source) {
			continue
		}
		if profile != nil && raw.Metadata["profileId"] != profile.ID {
			continue
		}
		if protocolID != "" && raw.ProtocolID != "" && raw.ProtocolID != protocolID {
			continue
		}
		if version != "" && raw.ProtocolVersion != "" && raw.ProtocolVersion != version {
			continue
		}
		validCount++
		if _, ok := standards[idx.MessageID]; ok {
			parsedCount++
		}
		if selectedRaw == nil {
			selectedRaw = idx
		}
	}
	ingest["recentCount"] = validCount
	ingest["simulationCount"] = simulationCount
	if selectedRaw != nil {
		idx := *selectedRaw
		ingest["rawReceived"] = true
		ingest["rawMessageId"] = idx.MessageID
		ingest["receivedAt"] = idx.ReceivedAt
		ingest["stage"] = "RAW_RECEIVED"
		ingest["parseError"] = idx.ParseError
		ingest["parseAttemptedAt"] = idx.ParseAttemptedAt
		if idx.ParseError != "" {
			ingest["stage"] = "PARSE_FAILED"
		}
		if standard, ok := standards[idx.MessageID]; ok {
			ingest["parsed"] = true
			ingest["stage"] = "PARSED"
			ingest["standardMessage"] = standard
		}
		rules := onboarding.ProductVerificationRules(p)
		if rules.MaxGapSeconds > 0 && idx.ReceivedAt < time.Now().Add(-time.Duration(rules.MaxGapSeconds)*time.Second).UnixMilli() {
			ingest["stale"] = true
		} else if ingest["parsed"] == true && parsedCount >= rules.MinMessages {
			ingest["continuouslyUpdating"] = true
		}
	}
	if since > 0 && ingest["parsed"] != true {
		if older, olderErr := s.engine.Repo.ListRawIndexes(ctx, ports.RawFilter{TenantID: tenant, DeviceID: d.ID, Start: 0, End: since - 1, Limit: 30}); olderErr == nil {
			olderStandards := s.loadStandardsByRawIndexes(ctx, tenant, older)
			for _, idx := range older {
				if _, ok := olderStandards[idx.MessageID]; !ok {
					continue
				}
				raw, rawErr := s.engine.GetRaw(ctx, idx)
				if rawErr != nil || raw.TenantID != tenant || raw.ProductID != d.ProductID || raw.DeviceID != d.ID || !fieldSource(raw.Source) {
					continue
				}
				ingest["previousParsedAt"] = idx.ReceivedAt
				break
			}
		}
	}
	return ingest, selectedRaw, nil
}

func profileTransport(p model.DeviceAccessProfile) string {
	return strings.ToUpper(strings.TrimSpace(p.Network))
}

// fieldSource tells whether a raw message came from a real device connection.
// Debug, sample, replay and management ingress are not evidence of onboarding.
func fieldSource(source string) bool {
	switch source {
	case "standard-http", "standard-mqtt", "device-http":
		return true
	}
	return strings.HasPrefix(source, "go-protocol-")
}

func (s *Server) connectionDiagnosis(ctx context.Context, tenant string, d model.ManagedDevice, p model.Product, productFound, isChild bool, parentGateway *model.ManagedDevice, profile *model.DeviceAccessProfile, ingest map[string]any, selected *model.RawArchiveIndex) onboarding.Diagnosis {
	plan, planErr := s.onboarding.Plan(ctx, tenant, p)
	in := onboarding.DiagnosisInput{
		ProductEnabled:  productFound && p.Status == "ENABLED",
		ProtocolValid:   planErr == nil && plan.Protocol.Published,
		DeviceEnabled:   d.Status == "ENABLED",
		UsesCredentials: d.UsesPlatformCredentials(p),
		IsChild:         isChild,
		ParentVisible:   parentGateway != nil,
		Profile:         profile,
	}
	if verification, err := s.onboarding.VerifyDevice(ctx, tenant, d.ID); err == nil {
		in.Verification = &verification
	}
	address := s.cfg.DeviceHTTPPublicURL
	if d.Connector == "MQTT" {
		address = s.cfg.MQTTPublicURL
	}
	if isChild && profile == nil && parentGateway != nil {
		// Children of a credential gateway report through the gateway's HTTP ingress.
		if gatewayProduct, err := s.engine.Repo.GetProduct(ctx, tenant, parentGateway.ProductID); err == nil && parentGateway.UsesPlatformCredentials(gatewayProduct) {
			in.UsesCredentials, address = true, s.cfg.DeviceHTTPPublicURL
		}
	}
	in.AddressReady = publicEndpoint(address) != ""
	in.Ingest = onboarding.IngestSummary{ConfigurationSaved: true, Parsed: ingest["parsed"] == true, Stale: ingest["stale"] == true, ContinuouslyUpdating: ingest["continuouslyUpdating"] == true}
	if selected != nil {
		in.Ingest.RawReceived, in.Ingest.ReceivedAt = true, selected.ReceivedAt
		if !in.Ingest.Parsed {
			in.Ingest.ParseError = selected.ParseError
		}
	}
	if at, ok := ingest["previousParsedAt"].(int64); ok {
		in.Ingest.PreviousParsedAt = at
	}
	diagnosis := onboarding.Diagnose(in)
	permissions, managed := ctx.Value(permissionsKey{}).(map[string]bool)
	if managed && !allowsRoute(permissions, "GET", "/api/v1/rules") {
		return diagnosis
	}
	check := onboarding.DiagnosisCheck{Key: "rules", Label: "规则条件核对", State: "waiting", Detail: "等待本次现场报文解析成功"}
	if msg, ok := ingest["standardMessage"].(model.StandardMessage); ok && msg.DeviceID == d.ID && msg.TenantID == tenant && msg.ProductID == d.ProductID {
		check.At = msg.Timestamp
		rules, err := s.engine.Repo.ListRules(ctx, tenant)
		if err != nil {
			check.State, check.Detail = "failed", "规则读取失败，请稍后重试"
		} else {
			applicable, matched := 0, 0
			for _, rule := range rules {
				if !rule.Enabled || rule.ProductID != "" && rule.ProductID != msg.ProductID {
					continue
				}
				applicable++
				if core.MatchRule(rule, msg) {
					matched++
				}
			}
			if applicable == 0 {
				check.Detail = "没有适用的启用规则，设备主动告警仍可入库"
			} else {
				check.State = "passed"
				check.Detail = fmt.Sprintf("按当前 %d 条适用规则复核，%d 条满足条件。持续时间与实际触发结果请查看告警记录", applicable, matched)
			}
		}
	}
	diagnosis.Checks = append(diagnosis.Checks, check)
	return diagnosis
}
