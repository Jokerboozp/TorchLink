package onboarding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
)

func DefaultVerificationRules() model.VerificationRules {
	return model.VerificationRules{Mode: "periodic", MinMessages: 2, WindowSeconds: 900, MaxGapSeconds: 900}
}

func NormalizeVerificationRules(v model.VerificationRules) (model.VerificationRules, error) {
	if v.Mode == "" {
		v = DefaultVerificationRules()
	}
	switch v.Mode {
	case "periodic", "low_frequency", "event", "child":
	default:
		return v, invalid("请选择周期、低频、事件或子设备验收方式")
	}
	if v.MinMessages == 0 {
		if v.Mode == "periodic" {
			v.MinMessages = 2
		} else {
			v.MinMessages = 1
		}
	}
	if v.WindowSeconds == 0 {
		if v.Mode == "low_frequency" {
			v.WindowSeconds = 86400
		} else {
			v.WindowSeconds = 900
		}
	}
	if v.MaxGapSeconds == 0 && v.Mode == "periodic" {
		v.MaxGapSeconds = v.WindowSeconds
	}
	if v.MinMessages < 1 || v.MinMessages > 100 || v.WindowSeconds < 1 || v.WindowSeconds > 30*86400 || v.MaxGapSeconds < 0 || v.MaxGapSeconds > v.WindowSeconds {
		return v, invalid("验收数量须为 1–100，时间窗口须在 1 秒至 30 天之间，最大间隔不能超过窗口")
	}
	validTypes := map[string]bool{"PROPERTY_REPORT": true, "EVENT_REPORT": true, "STATE_CHANGE": true, "ALARM_REPORT": true, "COMMAND_REPLY": true, "LOG_REPORT": true}
	for _, kind := range v.RequiredMessageTypes {
		if !validTypes[kind] {
			return v, invalid("验收消息类型无效")
		}
	}
	if len(v.RequiredProperties) > 100 || len(v.RequiredEvents) > 30 || len(v.RequiredMessageTypes) > 6 {
		return v, invalid("验收条件数量超出限制")
	}
	for _, key := range append(append([]string{}, v.RequiredProperties...), v.RequiredEvents...) {
		if strings.TrimSpace(key) == "" || len(key) > 128 {
			return v, invalid("验收字段和事件标识不能为空或超过 128 字节")
		}
	}
	if v.Mode == "event" && len(v.RequiredEvents) == 0 && len(v.RequiredMessageTypes) == 0 {
		return v, invalid("事件型验收请指定事件标识或消息类型")
	}
	return v, nil
}

func ProductVerificationRules(p model.Product) model.VerificationRules {
	if p.VerificationRules != nil {
		if v, err := NormalizeVerificationRules(*p.VerificationRules); err == nil {
			return v
		}
	}
	return DefaultVerificationRules()
}

func (s *Service) productSnapshot(ctx context.Context, tenant, productID string) (model.Product, AccessPlan, []model.DeviceAccessProfile, error) {
	p, err := s.Repo.GetProduct(ctx, tenant, productID)
	if err != nil {
		return model.Product{}, AccessPlan{}, nil, err
	}
	plan, err := s.Plan(ctx, tenant, p)
	if err != nil {
		return model.Product{}, AccessPlan{}, nil, err
	}
	all, err := s.Repo.ListDeviceAccessProfiles(ctx, tenant)
	if err != nil {
		return model.Product{}, AccessPlan{}, nil, err
	}
	profiles := make([]model.DeviceAccessProfile, 0)
	for _, profile := range all {
		if profile.ProductID == productID && profile.DeviceID == "" {
			profiles = append(profiles, profile)
		}
	}
	return p, plan, profiles, nil
}

func (s *Service) productFingerprint(p model.Product, plan AccessPlan, profiles []model.DeviceAccessProfile, rules model.VerificationRules) string {
	metadata := map[string]any{}
	for _, key := range []string{"identity", "firmware", "deviceParameters", "connectionDefaults", "autoRegisterPolicy"} {
		if value, ok := p.Metadata[key]; ok {
			metadata[key] = value
		}
	}
	normalized := make([]model.DeviceAccessProfile, 0, len(profiles))
	for _, profile := range profiles {
		profile.RuntimeStatus = ""
		profile.LastError = ""
		profile.LastSuccessAt = 0
		profile.LastErrorAt = 0
		profile.CreatedAt = 0
		profile.UpdatedAt = 0
		normalized = append(normalized, profile)
	}
	sort.Slice(normalized, func(i, j int) bool { return normalized[i].ID < normalized[j].ID })
	data, _ := json.Marshal(struct {
		ProtocolID, Version, Transport, PayloadFormat string
		Listener                                      *model.ProductListenerConfig
		Model                                         *model.ThingModel
		Metadata                                      map[string]any
		Profiles                                      []model.DeviceAccessProfile
		Rules                                         model.VerificationRules
	}{plan.Protocol.ID, plan.Protocol.Version, p.Transport, p.PayloadFormat, p.Listener, p.ThingModel, metadata, normalized, rules})
	fingerprint := Hash(string(data))
	transport := strings.ToUpper(p.Transport)
	if strings.Contains(transport, "TCP") || transport == "UDP" {
		return fingerprint
	}
	address := s.PublicHTTP
	if plan.Protocol.ID == parser.StandardProtocolID && transport != "HTTP" {
		address = s.PublicMQTT
	}
	if address == "" {
		return fingerprint
	}
	return Hash(fingerprint + "\x00" + address)
}

func (s *Service) TemplateFingerprint(ctx context.Context, tenant, productID string) (string, error) {
	p, plan, profiles, err := s.productSnapshot(ctx, tenant, productID)
	if err != nil {
		return "", err
	}
	return s.productFingerprint(p, plan, profiles, ProductVerificationRules(p)), nil
}

func (s *Service) TemplateReadiness(ctx context.Context, tenant, productID string) (string, bool, error) {
	p, err := s.Repo.GetProduct(ctx, tenant, productID)
	if err != nil {
		return "", false, err
	}
	plan, err := s.Plan(ctx, tenant, p)
	if err != nil {
		return "", false, err
	}
	status, ready := directReadiness(p, plan)
	return status, ready, nil
}

func fieldEvidenceSource(source string) bool {
	switch source {
	case "standard-http", "standard-mqtt", "device-http":
		return true
	}
	return strings.HasPrefix(source, "go-protocol-")
}

// VerifyDevice derives evidence exclusively from archived field ingress and its
// persisted parser result. A UI never submits an acceptance result.
func (s *Service) VerifyDevice(ctx context.Context, tenant, deviceID string) (model.DeviceVerification, error) {
	d, err := s.Repo.GetManagedDevice(ctx, tenant, deviceID)
	if err != nil {
		return model.DeviceVerification{}, err
	}
	p, plan, profiles, err := s.productSnapshot(ctx, tenant, d.ProductID)
	if err != nil {
		return model.DeviceVerification{}, err
	}
	rules := ProductVerificationRules(p)
	now := time.Now().UnixMilli()
	v := model.DeviceVerification{
		Status:        "WAITING",
		DeviceID:      d.ID,
		ProductID:     p.ID,
		Fingerprint:   s.productFingerprint(p, plan, profiles, rules),
		ProtocolID:    plan.Protocol.ID,
		Version:       plan.Protocol.Version,
		Checks:        []model.VerificationCheck{},
		RawMessageIDs: []string{},
		CheckedAt:     now,
		Since:         max(d.CreatedAt, p.CreatedAt, now-int64(rules.WindowSeconds)*1000),
	}
	v.Since = max(v.Since, d.UpdatedAt)
	if binding, e := s.Repo.GetProductProtocolBinding(ctx, tenant, p.ID); e == nil {
		v.Since = max(v.Since, binding.UpdatedAt)
	} else if !errors.Is(e, model.ErrNotFound) {
		return v, e
	}
	var profile *model.DeviceAccessProfile
	if d.ConnectorProfileID != "" {
		value, e := s.Repo.GetDeviceAccessProfile(ctx, tenant, d.ConnectorProfileID)
		if e != nil {
			return v, e
		}
		profile = &value
		v.ProfileID = value.ID
		v.ProfileFingerprint = value.ConfigurationFingerprint()
		v.Since = max(v.Since, value.UpdatedAt)
	}
	add := func(key, label string, ok bool, detail string) {
		state := "waiting"
		if ok {
			state = "passed"
		}
		v.Checks = append(v.Checks, model.VerificationCheck{Key: key, Label: label, State: state, Detail: detail})
	}
	add("configuration", "配置已保存", p.Status == "ENABLED" && d.Status == "ENABLED", "模板与设备须已启用")
	indexes, err := s.Repo.ListRawIndexes(ctx, ports.RawFilter{TenantID: tenant, DeviceID: d.ID, Start: v.Since, Limit: 1000})
	if err != nil {
		return v, err
	}
	if s.LoadRaw == nil {
		return v, errors.New("原文读取服务未配置，不能生成现场验收")
	}
	rawIDs := make([]string, len(indexes))
	for i, idx := range indexes {
		rawIDs[i] = idx.MessageID
	}
	standards, stdErr := s.Repo.GetStandardMessagesByRawIDs(ctx, tenant, rawIDs)
	types, props, events := map[string]bool{}, map[string]bool{}, map[string]bool{}
	times := []int64{}
	received := false
	latestParseFailed := false
	latestAt := int64(0)
	for _, idx := range indexes {
		raw, e := s.LoadRaw(ctx, idx)
		if e != nil {
			continue
		}
		if raw.TenantID != tenant || raw.ProductID != p.ID || raw.DeviceID != d.ID || !fieldEvidenceSource(raw.Source) || raw.ProtocolID != plan.Protocol.ID || raw.ProtocolVersion != plan.Protocol.Version {
			continue
		}
		if profile != nil && (raw.Metadata["profileId"] != profile.ID || raw.Metadata["profileFingerprint"] != v.ProfileFingerprint) {
			continue
		}
		if d.GatewayID != "" && (raw.GatewayID != d.GatewayID || raw.Metadata["childAddress"] != d.ChildAddress || raw.Metadata["childType"] != d.ChildType) {
			continue
		}
		received = true
		var msg model.StandardMessage
		if stdErr != nil {
			msg, e = s.Repo.GetStandardMessageByRaw(ctx, tenant, idx.MessageID)
		} else if found, ok := standards[idx.MessageID]; ok {
			msg, e = found, nil
		} else {
			e = model.ErrNotFound
		}
		if idx.ReceivedAt > latestAt {
			latestAt = idx.ReceivedAt
			latestParseFailed = e != nil
		}
		if e != nil {
			continue
		}
		if msg.TenantID != tenant || msg.ProductID != p.ID || msg.DeviceID != d.ID || msg.RawMessageID != idx.MessageID {
			continue
		}
		v.RawMessageIDs = append(v.RawMessageIDs, idx.MessageID)
		times = append(times, idx.ReceivedAt)
		types[string(msg.MessageType)] = true
		for key := range msg.Properties {
			props[key] = true
		}
		for _, key := range []string{"id", "event", "eventId", "identifier", "type", "code"} {
			if value, ok := msg.Event[key].(string); ok {
				events[value] = true
			}
		}
	}
	v.MessageCount = len(times)
	add("raw", "现场原文", received, "仅使用当前协议及连接的现场原文，排除模拟和回放")
	add("parsed", "解析成功", len(times) > 0 && !latestParseFailed, fmt.Sprintf("有效解析 %d 条；最新报文须解析成功", len(times)))
	add("count", "上报数量", len(times) >= rules.MinMessages, fmt.Sprintf("最近 %d 秒至少 %d 条", rules.WindowSeconds, rules.MinMessages))
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	if rules.MaxGapSeconds > 0 {
		stable := len(times) >= rules.MinMessages
		if stable {
			stable = now-times[len(times)-1] <= int64(rules.MaxGapSeconds)*1000
			for i := len(times) - rules.MinMessages + 1; i < len(times); i++ {
				stable = stable && times[i]-times[i-1] <= int64(rules.MaxGapSeconds)*1000
			}
		}
		add("interval", "上报间隔", stable, fmt.Sprintf("最新连续 %d 条间隔和最近上报距今均不超过 %d 秒", rules.MinMessages, rules.MaxGapSeconds))
	}
	for _, kind := range rules.RequiredMessageTypes {
		add("type:"+kind, "消息类型", types[kind], kind)
	}
	for _, key := range rules.RequiredProperties {
		add("property:"+key, "必需字段", props[key], key)
	}
	for _, key := range rules.RequiredEvents {
		add("event:"+key, "指定事件", events[key], key)
	}
	if rules.Mode == "child" || d.IsChild() {
		parent, pe := s.Repo.GetManagedDevice(ctx, tenant, d.GatewayID)
		valid := pe == nil && parent.Status == "ENABLED" && d.GatewayID != ""
		if valid {
			parentEvidence, e := s.verifyParentEvidence(ctx, tenant, parent.ID, v.Since)
			valid = e == nil && parentEvidence
		}
		add("parent", "主设备与子设备映射", valid, "主设备须在授权范围内且本窗口有成功解析的现场数据；子设备须有独立地址映射及原文")
	}
	all := len(v.Checks) > 0
	for _, check := range v.Checks {
		all = all && check.State == "passed"
	}
	if all {
		v.Status = "VERIFIED"
		v.VerifiedAt = now
	}
	return v, nil
}

func (s *Service) verifyParentEvidence(ctx context.Context, tenant, id string, since int64) (bool, error) {
	d, err := s.Repo.GetManagedDevice(ctx, tenant, id)
	if err != nil {
		return false, err
	}
	if d.Status != "ENABLED" || !d.IsGateway() {
		return false, nil
	}
	p, plan, _, err := s.productSnapshot(ctx, tenant, d.ProductID)
	if err != nil {
		return false, err
	}
	if p.Status != "ENABLED" {
		return false, nil
	}
	since = max(since, d.UpdatedAt)
	if binding, e := s.Repo.GetProductProtocolBinding(ctx, tenant, d.ProductID); e == nil {
		since = max(since, binding.UpdatedAt)
	}
	profileFingerprint := ""
	if d.ConnectorProfileID != "" {
		prof, e := s.Repo.GetDeviceAccessProfile(ctx, tenant, d.ConnectorProfileID)
		if e != nil {
			return false, e
		}
		since = max(since, prof.UpdatedAt)
		profileFingerprint = prof.ConfigurationFingerprint()
	}
	indexes, err := s.Repo.ListRawIndexes(ctx, ports.RawFilter{TenantID: tenant, DeviceID: id, Start: since, Limit: 100})
	if err != nil {
		return false, err
	}
	rawIDs := make([]string, len(indexes))
	for i, idx := range indexes {
		rawIDs[i] = idx.MessageID
	}
	standards, stdErr := s.Repo.GetStandardMessagesByRawIDs(ctx, tenant, rawIDs)
	for _, idx := range indexes {
		raw, e := s.LoadRaw(ctx, idx)
		if e == nil && raw.TenantID == tenant && raw.DeviceID == id && raw.ProductID == d.ProductID && raw.ProtocolID == plan.Protocol.ID && raw.ProtocolVersion == plan.Protocol.Version && (d.ConnectorProfileID == "" || (raw.Metadata["profileId"] == d.ConnectorProfileID && raw.Metadata["profileFingerprint"] == profileFingerprint)) && fieldEvidenceSource(raw.Source) {
			var standard model.StandardMessage
			var parseErr error
			if stdErr != nil {
				standard, parseErr = s.Repo.GetStandardMessageByRaw(ctx, tenant, idx.MessageID)
			} else if found, ok := standards[idx.MessageID]; ok {
				standard = found
			} else {
				parseErr = model.ErrNotFound
			}
			if parseErr == nil && standard.TenantID == tenant && standard.DeviceID == id && standard.ProductID == d.ProductID && standard.RawMessageID == idx.MessageID {
				return true, nil
			}
		}
	}
	return false, nil
}

func directReadiness(p model.Product, plan AccessPlan) (string, bool) {
	if p.Status == "ENABLED" && plan.Protocol.Published && (plan.Protocol.ParserType == parser.GoProtocolParserName || plan.Mode == ModeStandard) && plan.Mode != ModeUnsupported {
		return "PUBLISHED", true
	}
	return "UNVERIFIED", false
}

// PopulateReadiness derives each product's readiness directly from its bound
// published protocol release.
func (s *Service) PopulateReadiness(ctx context.Context, tenant string, items []model.Product) error {
	ids := make([]string, 0, len(items))
	for _, p := range items {
		ids = append(ids, p.ID)
	}
	releases, err := s.Repo.DirectProductReleases(ctx, tenant, ids)
	if err != nil {
		return err
	}
	for i := range items {
		p := &items[i]
		if release, ok := releases[p.ID]; ok {
			p.PreparationStatus, p.Reusable = directReadiness(*p, planFor(*p, release))
		} else {
			p.PreparationStatus, p.Reusable, err = s.TemplateReadiness(ctx, tenant, p.ID)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// TemplateRecord and SaveTemplateRecord are minimal compatibility helpers
// retained solely for legacy unowned batch onboarding tests.
func TemplateRecordID(productID string) string { return "template:" + productID }

func (s *Service) TemplateRecord(ctx context.Context, tenant, productID string) (model.OnboardingRecord, model.TemplatePreparation, error) {
	rec, err := s.Repo.GetOnboardingRecord(ctx, tenant, TemplateRecordID(productID))
	if errors.Is(err, model.ErrNotFound) {
		return model.OnboardingRecord{TenantID: tenant, ID: TemplateRecordID(productID), OwnerID: "template", Kind: "template-preparation"}, model.TemplatePreparation{Status: "DRAFT"}, nil
	}
	var v model.TemplatePreparation
	if err == nil {
		err = json.Unmarshal(rec.Body, &v)
	}
	return rec, v, err
}

func (s *Service) SaveTemplateRecord(ctx context.Context, rec model.OnboardingRecord, v model.TemplatePreparation) (model.OnboardingRecord, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return rec, err
	}
	rec.Body = body
	rec.Status = v.Status
	return s.Repo.SaveOnboardingRecord(ctx, rec, rec.Revision)
}
