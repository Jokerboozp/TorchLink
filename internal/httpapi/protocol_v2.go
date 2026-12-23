package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/onboarding"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
	"iot-platform/internal/protocolworker"
)

var protocolSegmentV2 = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func (s *Server) protocolDefinitionsV2(w http.ResponseWriter, r *http.Request) {
	tenant := claims(r).TenantID
	definitions, err := s.engine.Repo.ListProtocolDefinitions(r.Context(), tenant)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	releases, err := s.engine.Repo.ListProtocolReleases(r.Context(), tenant, "")
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	byProtocol := map[string][]model.ProtocolRelease{}
	for _, release := range releases {
		if !parser.ManagedParserType(release.ParserType) {
			continue
		}
		byProtocol[release.ProtocolID] = append(byProtocol[release.ProtocolID], release)
	}
	items := make([]map[string]any, 0, len(definitions)+1)
	hasStandard := false
	for _, definition := range definitions {
		if len(byProtocol[definition.ID]) == 0 {
			continue
		}
		if definition.ID == "iot-standard" {
			hasStandard = true
		}
		items = append(items, map[string]any{"definition": definition, "releases": byProtocol[definition.ID]})
	}
	if !hasStandard {
		stdRel := byProtocol["iot-standard"]
		if len(stdRel) == 0 {
			stdRel = []model.ProtocolRelease{{
				ProtocolID:    "iot-standard",
				TenantID:      tenant,
				Version:       "1.0.0",
				Transport:     "MQTT_HTTP",
				PayloadFormat: "json",
				ParserType:    parser.StandardParserName,
				Capabilities:  []string{"decode"},
				Status:        "PUBLISHED",
			}}
		}
		items = append([]map[string]any{{
			"definition": model.ProtocolDefinition{
				ID:          "iot-standard",
				TenantID:    tenant,
				Name:        "平台内置标准 JSON 协议",
				Vendor:      "内置",
				Description: "支持通过 MQTT / HTTP 直接上报标准 JSON 物模型、事件与告警报文。",
			},
			"releases": stdRel,
		}}, items...)
	}
	write(w, 200, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) protocolReleasesV2(w http.ResponseWriter, r *http.Request) {
	items, err := s.engine.Repo.ListProtocolReleases(r.Context(), claims(r).TenantID, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	items = slices.DeleteFunc(items, func(rel model.ProtocolRelease) bool { return !parser.ManagedParserType(rel.ParserType) })
	write(w, 200, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) publishProtocolReleaseV2(w http.ResponseWriter, r *http.Request) {
	if !s.protocolCodeAllowed(r) {
		problem(w, 403, "预编译 Go 协议包仅限平台管理员发布")
		return
	}
	tenant, id, version := claims(r).TenantID, r.PathValue("id"), r.PathValue("version")
	release, err := s.engine.Repo.GetProtocolRelease(r.Context(), tenant, id, version)
	if err != nil {
		problem(w, 404, "protocol release not found")
		return
	}
	if release.ParserType != parser.GoProtocolParserName {
		problem(w, 422, "仅支持预编译 Go 协议包")
		return
	}
	if release.Status == "REVOKED" {
		problem(w, 409, "revoked release cannot be published")
		return
	}
	if err = validateProtocolReleaseV2(release); err != nil {
		problem(w, 422, err.Error())
		return
	}
	if release.ParserType == parser.GoProtocolParserName && artifactTestCountV2(release.Artifact) == 0 {
		problem(w, 422, "custom protocol release has no passing package test cases")
		return
	}
	if release.Artifact["generatedMapping"] == true && release.Status != "VALIDATED" && release.Status != "PUBLISHED" {
		problem(w, 422, "请先用真实样本完成解析预览")
		return
	}
	now := time.Now().UnixMilli()
	if err = s.engine.Repo.UpdateProtocolReleaseStatus(r.Context(), tenant, id, version, "PUBLISHED", now); err != nil {
		s.fail(w, r, err, "")
		return
	}
	s.engine.ProtocolsChanged(tenant)
	release.Status = "PUBLISHED"
	release.PublishedAt = now
	s.audit(r, "protocol.v2.release.publish", "protocolRelease", id+"@"+version, nil)
	write(w, 200, release)
}

func (s *Server) bindProductProtocolV2(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProtocolID string `json:"protocolId"`
		Version    string `json:"version"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	binding, err := s.bindProtocolRelease(r, in.ProtocolID, in.Version, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err, "绑定协议版本失败")
		return
	}
	write(w, 200, binding)
}

func (s *Server) rollbackProductProtocolV2(w http.ResponseWriter, r *http.Request) {
	tenant, productID := claims(r).TenantID, r.PathValue("id")
	current, err := s.engine.Repo.GetProductProtocolBinding(r.Context(), tenant, productID)
	if err != nil || current.PreviousVersion == "" {
		problem(w, 409, "there is no previous protocol release to roll back to")
		return
	}
	binding, err := s.switchProduct(r, firstNonBlank(current.PreviousProtocolID, current.ProtocolID), current.PreviousVersion, productID, nil, &current)
	if err != nil {
		s.fail(w, r, err, "绑定协议版本失败")
		return
	}
	write(w, 200, binding)
}

func (s *Server) productProtocolBindingImpact(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tenant, productID := claims(r).TenantID, r.PathValue("id")
	protocolID := strings.TrimSpace(r.URL.Query().Get("protocolId"))
	version := strings.TrimSpace(r.URL.Query().Get("version"))
	if protocolID == "" || version == "" {
		problem(w, 422, "protocolId and version are required")
		return
	}
	product, err := s.engine.Repo.GetProduct(ctx, tenant, productID)
	if err != nil {
		problem(w, 404, "product not found")
		return
	}
	if protocolID == parser.StandardProtocolID && version == "1.0.0" {
		_ = s.onboarding.EnsureStandardRelease(ctx, tenant)
	}
	target, err := s.engine.Repo.GetProtocolRelease(ctx, tenant, protocolID, version)
	if err != nil {
		problem(w, 404, "protocol release not found")
		return
	}
	currentBinding, _ := s.engine.Repo.GetProductProtocolBinding(ctx, tenant, productID)

	// Affected devices & online/offline breakdown (respecting caller's device scope).
	devices, totalDevices, err := s.engine.Repo.ListManagedDevicesFiltered(ctx, ports.DeviceFilter{
		TenantID:         tenant,
		RestrictProducts: true,
		ProductIDs:       []string{productID},
	}, 500, 0)
	if err != nil {
		s.fail(w, r, err, "读取受影响设备失败")
		return
	}
	onlineDevices, offlineDevices := 0, 0
	if len(devices) > 0 {
		ids := make([]string, 0, len(devices))
		for _, d := range devices {
			ids = append(ids, d.ID)
		}
		if states, stErr := s.engine.Repo.GetDeviceStatesByIDs(ctx, tenant, ids); stErr == nil {
			for _, st := range states {
				switch strings.ToUpper(strings.TrimSpace(st.BusinessStatus)) {
				case "ONLINE", "ALARM":
					onlineDevices++
				case "OFFLINE", "SUSPECTED_OFFLINE":
					offlineDevices++
				}
			}
		}
	}

	// Compare current product properties against target release properties.
	currentProps := map[string]model.ThingField{}
	if product.ThingModel != nil {
		for _, f := range product.ThingModel.Properties {
			if f.Identifier != "" {
				currentProps[f.Identifier] = f
			}
		}
	}
	candidateProduct := product
	candidateProduct.ThingModel = nil
	applyProtocolMetadataToProduct(&candidateProduct, target)
	targetProps := map[string]model.ThingField{}
	if candidateProduct.ThingModel != nil {
		for _, f := range candidateProduct.ThingModel.Properties {
			if f.Identifier != "" {
				targetProps[f.Identifier] = f
			}
		}
	}
	addedProps, removedProps, changedProps := []string{}, []string{}, []string{}
	if len(targetProps) > 0 {
		for id, tf := range targetProps {
			cf, existed := currentProps[id]
			if !existed {
				addedProps = append(addedProps, id)
			} else if cf.DataType != tf.DataType || cf.Unit != tf.Unit {
				changedProps = append(changedProps, id)
			}
		}
		for id := range currentProps {
			if _, ok := targetProps[id]; !ok {
				removedProps = append(removedProps, id)
			}
		}
	}
	slices.Sort(addedProps)
	slices.Sort(removedProps)
	slices.Sort(changedProps)

	// Find alarm rules referencing removed properties.
	removedSet := map[string]bool{}
	for _, id := range removedProps {
		removedSet[id] = true
	}
	type impactedRule struct {
		ID            string   `json:"id"`
		Name          string   `json:"name"`
		Enabled       bool     `json:"enabled"`
		MissingFields []string `json:"missingFields"`
	}
	affectedRules := []impactedRule{}
	if len(removedSet) > 0 {
		if rules, rErr := s.engine.Repo.ListRules(ctx, tenant); rErr == nil {
			for _, rule := range rules {
				if rule.ProductID != "" && rule.ProductID != productID {
					continue
				}
				missing := []string{}
				seen := map[string]bool{}
				for _, cond := range append(append([]model.RuleCondition{}, rule.Conditions...), rule.Recovery...) {
					if strings.HasPrefix(cond.Field, "tags.") {
						continue
					}
					field := strings.TrimPrefix(strings.TrimPrefix(cond.Field, "properties."), "event.")
					if removedSet[field] && !seen[field] {
						seen[field] = true
						missing = append(missing, field)
					}
				}
				if len(missing) > 0 {
					slices.Sort(missing)
					affectedRules = append(affectedRules, impactedRule{
						ID:            rule.ID,
						Name:          rule.Name,
						Enabled:       rule.Enabled,
						MissingFields: missing,
					})
				}
			}
		}
	}

	warnings := []string{}
	riskLevel := "low"
	if target.Status != "PUBLISHED" {
		warnings = append(warnings, fmt.Sprintf("目标版本状态为 %s，发布后方可正式绑定。", target.Status))
		riskLevel = "high"
	}
	if product.Transport != "" && target.Transport != "" && !strings.EqualFold(product.Transport, target.Transport) {
		warnings = append(warnings, fmt.Sprintf("传输方式将从 %s 变更为 %s，请核对设备连接配置。", product.Transport, target.Transport))
		if riskLevel == "low" {
			riskLevel = "medium"
		}
	}
	if len(affectedRules) > 0 {
		warnings = append(warnings, fmt.Sprintf("有 %d 条告警规则引用了新版本将移除的物模型字段，切换前请先调整规则。", len(affectedRules)))
		riskLevel = "high"
	} else if len(removedProps) > 0 && totalDevices > 0 {
		warnings = append(warnings, fmt.Sprintf("新版本将移除 %d 个物模型字段，影响 %d 台设备。", len(removedProps), totalDevices))
		if riskLevel == "low" {
			riskLevel = "medium"
		}
	}
	write(w, 200, map[string]any{
		"productId":         productID,
		"currentProtocolId": currentBinding.ProtocolID,
		"currentVersion":    currentBinding.Version,
		"targetProtocolId":  protocolID,
		"targetVersion":     version,
		"targetStatus":      target.Status,
		"riskLevel":         riskLevel,
		"totalDevices":      totalDevices,
		"onlineDevices":     onlineDevices,
		"offlineDevices":    offlineDevices,
		"addedProperties":   addedProps,
		"removedProperties": removedProps,
		"changedProperties": changedProps,
		"affectedRules":     affectedRules,
		"warnings":          warnings,
	})
}

func (s *Server) regressProtocolReleaseV2(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tenant, protocolID, version := claims(r).TenantID, r.PathValue("id"), r.PathValue("version")
	var in struct {
		ProductID string `json:"productId"`
		Limit     int    `json:"limit"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	in.ProductID = strings.TrimSpace(in.ProductID)
	if in.ProductID == "" {
		problem(w, 422, "productId is required")
		return
	}
	if in.Limit <= 0 {
		in.Limit = 10
	}
	if in.Limit > 20 {
		in.Limit = 20
	}
	if protocolID == parser.StandardProtocolID && version == "1.0.0" {
		_ = s.onboarding.EnsureStandardRelease(ctx, tenant)
	}
	target, err := s.engine.Repo.GetProtocolRelease(ctx, tenant, protocolID, version)
	if err != nil {
		problem(w, 404, "protocol release not found")
		return
	}
	if !parser.ManagedParserType(target.ParserType) {
		problem(w, 422, "仅支持对预编译 Go 协议包或标准协议执行回归测试")
		return
	}
	// Resolve current active release for comparison if different from target.
	var baseline *model.ProtocolRelease
	if binding, bErr := s.engine.Repo.GetProductProtocolBinding(ctx, tenant, in.ProductID); bErr == nil && (binding.ProtocolID != protocolID || binding.Version != version) {
		if rel, rErr := s.engine.Repo.GetProtocolRelease(ctx, tenant, binding.ProtocolID, binding.Version); rErr == nil && parser.ManagedParserType(rel.ParserType) {
			baseline = &rel
		}
	}
	indices, err := s.engine.Repo.ListRawIndexes(ctx, ports.RawFilter{
		TenantID:  tenant,
		ProductID: in.ProductID,
		Limit:     in.Limit,
	})
	if err != nil {
		s.fail(w, r, err, "读取历史原始报文失败")
		return
	}
	type regressItem struct {
		RawMessageID string         `json:"rawMessageId"`
		DeviceID     string         `json:"deviceId"`
		ReceivedAt   int64          `json:"receivedAt"`
		Status       string         `json:"status"` // passed | changed | failed
		MessageType  string         `json:"messageType,omitempty"`
		Properties   map[string]any `json:"properties,omitempty"`
		AddedKeys    []string       `json:"addedKeys,omitempty"`
		RemovedKeys  []string       `json:"removedKeys,omitempty"`
		ChangedKeys  []string       `json:"changedKeys,omitempty"`
		Error        string         `json:"error,omitempty"`
	}
	items := make([]regressItem, 0, len(indices))
	passed, changed, failed := 0, 0, 0
	for _, idx := range indices {
		raw, gErr := s.engine.GetRaw(ctx, idx)
		if gErr != nil {
			failed++
			items = append(items, regressItem{RawMessageID: idx.MessageID, DeviceID: idx.DeviceID, ReceivedAt: idx.ReceivedAt, Status: "failed", Error: "原始报文读取失败"})
			continue
		}
		targetMsg, tErr := s.engine.Parsers.ParseVersionWithConfigContext(ctx, target.ParserType, "", target.Config, raw)
		if tErr != nil {
			failed++
			items = append(items, regressItem{RawMessageID: idx.MessageID, DeviceID: idx.DeviceID, ReceivedAt: idx.ReceivedAt, Status: "failed", Error: tErr.Error()})
			continue
		}
		entry := regressItem{
			RawMessageID: idx.MessageID,
			DeviceID:     idx.DeviceID,
			ReceivedAt:   idx.ReceivedAt,
			Status:       "passed",
			MessageType:  string(targetMsg.MessageType),
			Properties:   targetMsg.Properties,
		}
		if baseline != nil {
			if baseMsg, bErr := s.engine.Parsers.ParseVersionWithConfigContext(ctx, baseline.ParserType, "", baseline.Config, raw); bErr == nil {
				for k, tv := range targetMsg.Properties {
					bv, ok := baseMsg.Properties[k]
					if !ok {
						entry.AddedKeys = append(entry.AddedKeys, k)
					} else if fmt.Sprint(bv) != fmt.Sprint(tv) {
						entry.ChangedKeys = append(entry.ChangedKeys, k)
					}
				}
				for k := range baseMsg.Properties {
					if _, ok := targetMsg.Properties[k]; !ok {
						entry.RemovedKeys = append(entry.RemovedKeys, k)
					}
				}
				slices.Sort(entry.AddedKeys)
				slices.Sort(entry.RemovedKeys)
				slices.Sort(entry.ChangedKeys)
				if baseMsg.MessageType != targetMsg.MessageType || len(entry.AddedKeys)+len(entry.RemovedKeys)+len(entry.ChangedKeys) > 0 {
					entry.Status = "changed"
				}
			}
		}
		if entry.Status == "changed" {
			changed++
		} else {
			passed++
		}
		items = append(items, entry)
	}
	write(w, 200, map[string]any{
		"protocolId": protocolID,
		"version":    version,
		"productId":  in.ProductID,
		"total":      len(items),
		"passed":     passed,
		"changed":    changed,
		"failed":     failed,
		"items":      items,
	})
}

func (s *Server) bindProtocolRelease(r *http.Request, protocolID, version, productID string) (model.ProductProtocolBinding, error) {
	return s.switchProduct(r, protocolID, version, productID, nil, nil)
}
func (s *Server) switchProduct(r *http.Request, protocolID, version, productID string, saved *onboarding.ProductSave, rollback *model.ProductProtocolBinding) (model.ProductProtocolBinding, error) {
	tenant := claims(r).TenantID
	if protocolID == parser.StandardProtocolID {
		if version == "" {
			version = "1.0.0"
		}
		if err := s.onboarding.EnsureStandardRelease(r.Context(), tenant); err != nil {
			return model.ProductProtocolBinding{}, err
		}
	}
	release, err := s.engine.Repo.GetProtocolRelease(r.Context(), tenant, protocolID, version)
	if err != nil {
		return model.ProductProtocolBinding{}, model.Invalid("protocol release not found")
	}
	if release.Status != "PUBLISHED" {
		return model.ProductProtocolBinding{}, model.Invalid("only a published protocol release can be bound")
	}
	if release.ParserType != parser.GoProtocolParserName && !(release.ParserType == parser.StandardParserName && protocolID == parser.StandardProtocolID && version == "1.0.0") {
		return model.ProductProtocolBinding{}, model.Invalid("仅支持已发布的 Go 协议包或内置标准协议")
	}
	var product model.Product
	var before *model.Product
	if saved != nil {
		product = saved.Product
		before = saved.Previous
	} else {
		old, e := s.engine.Repo.GetProduct(r.Context(), tenant, productID)
		if e != nil {
			return model.ProductProtocolBinding{}, e
		}
		before = &old
		data, _ := json.Marshal(old)
		if err = json.Unmarshal(data, &product); err != nil {
			return model.ProductProtocolBinding{}, err
		}
	}
	if l := product.Listener; l != nil && l.Enabled {
		l.Network = strings.ToLower(strings.TrimSpace(l.Network))
		if l.Network == "" {
			l.Network = strings.ToLower(product.Transport)
		}
		if l.Port < 1 || l.Port > 65535 || l.IdleTimeoutSec < 0 || l.IdleTimeoutSec > 3600 || (l.Network != "tcp" && l.Network != "udp") || !listenerSupports(release, l.Network) {
			return model.ProductProtocolBinding{}, model.Invalid("监听端口、超时或协议 ingress 能力与网络不匹配")
		}
	}
	profiles, err := s.engine.Repo.ListDeviceAccessProfiles(r.Context(), tenant)
	if err != nil {
		return model.ProductProtocolBinding{}, err
	}
	for _, profile := range profiles {
		if profile.Enabled && profile.ProductID == productID && len(profile.Queries) > 0 && !protocolworker.HasCapability(release, "encode") {
			return model.ProductProtocolBinding{}, model.Invalid("该产品已有定时查询，新版本必须保留 encode 能力")
		}
		if profile.Enabled && profile.Mode == "listener" && profile.ProductID == productID && !listenerSupports(release, profile.Network) {
			return model.ProductProtocolBinding{}, model.Invalid("新版本不支持该产品已启用的 TCP/UDP 接入实例")
		}
	}
	previous, previousProtocol := "", ""
	var expected *model.ProductProtocolBinding
	if old, getErr := s.engine.Repo.GetProductProtocolBinding(r.Context(), tenant, productID); getErr == nil {
		if rollback != nil && old != *rollback {
			return model.ProductProtocolBinding{}, model.ErrBindingChanged
		}
		if old.ProtocolID == protocolID && old.Version == version {
			if saved == nil {
				return old, nil
			}
			previous, previousProtocol = old.PreviousVersion, old.PreviousProtocolID
		} else {
			previous, previousProtocol = old.Version, old.ProtocolID
		}
		expected = &old
	} else if !errors.Is(getErr, model.ErrNotFound) {
		return model.ProductProtocolBinding{}, getErr
	}
	if rollback != nil && expected == nil {
		return model.ProductProtocolBinding{}, model.ErrBindingChanged
	}
	binding := model.ProductProtocolBinding{TenantID: tenant, ProductID: productID, ProtocolID: protocolID, Version: version, PreviousVersion: previous, PreviousProtocolID: previousProtocol, UpdatedAt: time.Now().UnixMilli()}
	if before != nil {
		binding.UpdatedAt = max(binding.UpdatedAt, before.UpdatedAt+1)
	}
	shim := legacyProtocolShim(release)
	product.ProtocolPackageID = shim.ID
	// A dual-network protocol keeps the network the template was narrowed to.
	if narrowed := strings.ToUpper(product.Transport); !((release.Transport == "MQTT_HTTP" && (narrowed == "MQTT" || narrowed == "HTTP")) || (strings.EqualFold(release.Transport, "TCP_UDP") && (narrowed == "TCP" || narrowed == "UDP"))) {
		product.Transport = release.Transport
	}
	product.PayloadFormat = release.PayloadFormat
	if expected == nil || expected.ProtocolID != protocolID || expected.Version != version {
		delete(product.Metadata, "faultCodes")
		applyProtocolMetadataToProduct(&product, release)
	}
	if err = onboarding.ValidateThingModel(product.ThingModel); err != nil {
		return binding, model.Invalid(err.Error())
	}
	product.UpdatedAt = binding.UpdatedAt
	if err = s.engine.Repo.SwitchProductProtocol(r.Context(), model.ProtocolSwitch{Create: before == nil, ExpectedProduct: before, Product: product, Package: shim, Binding: binding, Expected: expected, RequireUnused: false}); err != nil {
		return binding, err
	}
	s.engine.ProtocolsChanged(tenant)
	if saved != nil {
		saved.Product = product
	}
	s.audit(r, "protocol.v2.binding.switch", "product", productID, map[string]any{"protocolId": protocolID, "version": version, "previousVersion": previous})
	return binding, nil
}

// applyProtocolMetadataToProduct inherits self-declared deviceCategory,
// thingModel properties, and faultCodes from a Go SDK protocol release.
func applyProtocolMetadataToProduct(product *model.Product, release model.ProtocolRelease) {
	if product == nil || len(release.Artifact) == 0 {
		return
	}
	if cat, ok := release.Artifact["deviceCategory"].(string); ok && strings.TrimSpace(cat) != "" {
		product.Category = strings.TrimSpace(cat)
	}
	if rawProps, ok := release.Artifact["properties"]; ok && rawProps != nil {
		if data, err := json.Marshal(rawProps); err == nil {
			var defs []struct {
				Code        string   `json:"code"`
				Name        string   `json:"name"`
				Type        string   `json:"type"`
				Unit        string   `json:"unit"`
				Min         *float64 `json:"min"`
				Max         *float64 `json:"max"`
				Description string   `json:"description"`
			}
			if json.Unmarshal(data, &defs) == nil && len(defs) > 0 {
				existing := map[string]model.ThingField{}
				if product.ThingModel != nil {
					for _, prev := range product.ThingModel.Properties {
						if prev.Identifier != "" {
							existing[prev.Identifier] = prev
						}
					}
				}
				fields := make([]model.ThingField, 0, len(defs))
				for _, d := range defs {
					if strings.TrimSpace(d.Code) == "" {
						continue
					}
					dt := strings.TrimSpace(d.Type)
					if dt == "" {
						dt = "number"
					}
					field := model.ThingField{
						Identifier: d.Code,
						Name:       firstNonBlank(d.Name, d.Code),
						DataType:   dt,
						Unit:       d.Unit,
						Min:        d.Min,
						Max:        d.Max,
					}
					if prev, found := existing[d.Code]; found {
						field.AlarmLow = prev.AlarmLow
						field.AlarmHigh = prev.AlarmHigh
					}
					fields = append(fields, field)
				}
				if len(fields) > 0 {
					if product.ThingModel == nil {
						product.ThingModel = &model.ThingModel{}
					}
					product.ThingModel.Properties = fields
				}
			}
		}
	}
	if rawFaults, ok := release.Artifact["faultCodes"]; ok && rawFaults != nil {
		if product.Metadata == nil {
			product.Metadata = map[string]any{}
		}
		product.Metadata["faultCodes"] = rawFaults
	}
}

func validateProtocolReleaseV2(release model.ProtocolRelease) error {
	if strings.TrimSpace(release.Transport) == "" || strings.TrimSpace(release.PayloadFormat) == "" {
		return errors.New("transport and payloadFormat are required")
	}
	switch release.ParserType {
	case parser.GoProtocolParserName:
		artifact, ok := release.Config["artifact"].(map[string]any)
		if !ok || strings.TrimSpace(fmt.Sprint(artifact["path"])) == "" {
			return errors.New("custom protocol release artifact is missing")
		}
		if artifact["runtime"] != protocolworker.Runtime {
			return errors.New("protocol runtime must be go-protocol-v2")
		}
	case parser.StandardParserName:
		return nil
	default:
		return errors.New("仅支持发布预编译 Go 协议包或内置标准协议")
	}
	return nil
}

func jsonValue(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func artifactTestCountV2(artifact map[string]any) int {
	value := artifact["testCases"]
	switch v := value.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		n, _ := strconv.Atoi(v.String())
		return n
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	default:
		return 0
	}
}

func formBoolStrict(r *http.Request, name string, fallback bool) (bool, error) {
	v := strings.TrimSpace(r.FormValue(name))
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", name)
	}
	return n, nil
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func contextWithMaximum(r *http.Request, maximum time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := r.Context().Deadline(); ok && time.Until(deadline) < maximum {
		return context.WithCancel(r.Context())
	}
	return context.WithTimeout(r.Context(), maximum)
}
