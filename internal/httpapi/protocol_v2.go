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
				Code string   `json:"code"`
				Name string   `json:"name"`
				Type string   `json:"type"`
				Unit string   `json:"unit"`
				Min  *float64 `json:"min"`
				Max  *float64 `json:"max"`
			}
			if json.Unmarshal(data, &defs) == nil && len(defs) > 0 {
				fields := make([]model.ThingField, 0, len(defs))
				for _, d := range defs {
					if strings.TrimSpace(d.Code) == "" {
						continue
					}
					dt := strings.TrimSpace(d.Type)
					if dt == "" {
						dt = "number"
					}
					fields = append(fields, model.ThingField{
						Identifier: d.Code,
						Name:       firstNonBlank(d.Name, d.Code),
						DataType:   dt,
						Unit:       d.Unit,
						Min:        d.Min,
						Max:        d.Max,
					})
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
	case parser.PollResponseParserName:
		_, err := parser.PollPoints(release.Config)
		return err
	case parser.ModbusTCPParserName, parser.ModbusRTUParserName:
		_, err := releaseBlocksForAPI(release)
		return err
	case parser.GoProtocolParserName:
		artifact, ok := release.Config["artifact"].(map[string]any)
		if !ok || strings.TrimSpace(fmt.Sprint(artifact["path"])) == "" {
			return errors.New("custom protocol release artifact is missing")
		}
		if artifact["runtime"] != protocolworker.Runtime {
			return errors.New("protocol runtime must be go-protocol-v2")
		}
	case "configurable_json_parser", "configurable_hex_parser":
		if len(release.Config) == 0 {
			return errors.New("configurable protocol release config is required")
		}
	default:
		return errors.New("unsupported protocol v2 parserType")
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
