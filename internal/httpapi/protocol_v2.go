package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"iot-platform/internal/model"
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
		byProtocol[release.ProtocolID] = append(byProtocol[release.ProtocolID], release)
	}
	items := make([]map[string]any, 0, len(definitions)+1)
	hasStandard := false
	for _, definition := range definitions {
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

func (s *Server) saveProtocolDefinitionV2(w http.ResponseWriter, r *http.Request) {
	var v model.ProtocolDefinition
	if decode(w, r, &v) != nil {
		return
	}
	v.ID = strings.TrimSpace(v.ID)
	v.Name = strings.TrimSpace(v.Name)
	if !protocolSegmentV2.MatchString(v.ID) || v.Name == "" {
		problem(w, 422, "id and name are required; id may contain letters, numbers, dot, underscore and hyphen")
		return
	}
	v.TenantID = claims(r).TenantID
	now := time.Now().UnixMilli()
	if old, err := s.engine.Repo.GetProtocolDefinition(r.Context(), v.TenantID, v.ID); err == nil {
		v.CreatedAt = old.CreatedAt
	}
	if v.CreatedAt == 0 {
		v.CreatedAt = now
	}
	v.UpdatedAt = now
	if err := s.engine.Repo.SaveProtocolDefinition(r.Context(), v); err != nil {
		s.fail(w, r, err, "")
		return
	}
	s.audit(r, "protocol.v2.definition.save", "protocol", v.ID, nil)
	write(w, 201, v)
}

func (s *Server) protocolReleasesV2(w http.ResponseWriter, r *http.Request) {
	items, err := s.engine.Repo.ListProtocolReleases(r.Context(), claims(r).TenantID, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	write(w, 200, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) createProtocolReleaseV2(w http.ResponseWriter, r *http.Request) {
	var v model.ProtocolRelease
	if decode(w, r, &v) != nil {
		return
	}
	v.TenantID = claims(r).TenantID
	v.ProtocolID = r.PathValue("id")
	if _, err := s.engine.Repo.GetProtocolDefinition(r.Context(), v.TenantID, v.ProtocolID); err != nil {
		problem(w, 404, "protocol definition not found")
		return
	}
	if !protocolSegmentV2.MatchString(v.Version) {
		problem(w, 422, "version is required and contains unsupported characters")
		return
	}
	if v.ParserType == "" {
		problem(w, 422, "parserType is required")
		return
	}
	if v.ParserType == parser.GoProtocolParserName {
		problem(w, 422, "custom Go releases must be uploaded as a versioned ZIP package")
		return
	}
	if v.ParserType != "configurable_json_parser" && v.ParserType != "configurable_hex_parser" {
		problem(w, 422, "unsupported protocol v2 parserType")
		return
	}
	if v.Status == "" {
		v.Status = "DRAFT"
	}
	if v.Status != "DRAFT" && v.Status != "VALIDATED" {
		problem(w, 422, "a release must be created as DRAFT or VALIDATED and published separately")
		return
	}
	if v.Transport == "" {
		v.Transport = "MQTT"
	}
	if v.PayloadFormat == "" {
		v.PayloadFormat = "json"
	}
	if err := validateProtocolReleaseV2(v); err != nil {
		problem(w, 422, err.Error())
		return
	}
	v.CreatedAt = time.Now().UnixMilli()
	if err := s.engine.Repo.CreateProtocolRelease(r.Context(), v); err != nil {
		problem(w, http.StatusConflict, err.Error())
		return
	}
	s.audit(r, "protocol.v2.release.create", "protocolRelease", v.ProtocolID+"@"+v.Version, map[string]any{"status": v.Status})
	write(w, 201, v)
}

func (s *Server) publishProtocolReleaseV2(w http.ResponseWriter, r *http.Request) {
	tenant, id, version := claims(r).TenantID, r.PathValue("id"), r.PathValue("version")
	release, err := s.engine.Repo.GetProtocolRelease(r.Context(), tenant, id, version)
	if err != nil {
		problem(w, 404, "protocol release not found")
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
	binding, err := s.bindProtocolRelease(r, firstNonBlank(current.PreviousProtocolID, current.ProtocolID), current.PreviousVersion, productID)
	if err != nil {
		s.fail(w, r, err, "绑定协议版本失败")
		return
	}
	write(w, 200, binding)
}

func (s *Server) bindProtocolRelease(r *http.Request, protocolID, version, productID string) (model.ProductProtocolBinding, error) {
	tenant := claims(r).TenantID
	if protocolID == "iot-standard" && (version == "" || version == "1.0.0") {
		version = "1.0.0"
		if _, err := s.engine.Repo.GetProtocolRelease(r.Context(), tenant, protocolID, version); errors.Is(err, model.ErrNotFound) {
			now := time.Now().UnixMilli()
			_ = s.engine.Repo.SaveProtocolDefinition(r.Context(), model.ProtocolDefinition{
				ID:          "iot-standard",
				TenantID:    tenant,
				Name:        "平台内置标准 JSON 协议",
				Vendor:      "内置",
				Description: "支持通过 MQTT / HTTP 直接上报标准 JSON 物模型、事件与告警报文。",
				CreatedAt:   now,
				UpdatedAt:   now,
			})
			_ = s.engine.Repo.CreateProtocolRelease(r.Context(), model.ProtocolRelease{
				ProtocolID:    "iot-standard",
				TenantID:      tenant,
				Version:       "1.0.0",
				Transport:     "MQTT_HTTP",
				PayloadFormat: "json",
				ParserType:    parser.StandardParserName,
				Capabilities:  []string{"decode"},
				Status:        "PUBLISHED",
				CreatedAt:     now,
				PublishedAt:   now,
			})
		}
	}
	release, err := s.engine.Repo.GetProtocolRelease(r.Context(), tenant, protocolID, version)
	if err != nil {
		return model.ProductProtocolBinding{}, model.Invalid("protocol release not found")
	}
	if release.Status != "PUBLISHED" {
		return model.ProductProtocolBinding{}, model.Invalid("only a published protocol release can be bound")
	}
	product, err := s.engine.Repo.GetProduct(r.Context(), tenant, productID)
	if err != nil {
		return model.ProductProtocolBinding{}, model.Invalid("product not found")
	}
	if current, e := s.engine.Repo.GetProductProtocolBinding(r.Context(), tenant, productID); e == nil && current.ProtocolID == protocolID && current.Version == version {
		return current, nil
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
		if old.ProtocolID == protocolID && old.Version == version {
			return old, nil
		}
		previous, previousProtocol, expected = old.Version, old.ProtocolID, &old
	} else if !errors.Is(getErr, model.ErrNotFound) {
		return model.ProductProtocolBinding{}, getErr
	}
	binding := model.ProductProtocolBinding{TenantID: tenant, ProductID: productID, ProtocolID: protocolID, Version: version, PreviousVersion: previous, PreviousProtocolID: previousProtocol, UpdatedAt: time.Now().UnixMilli()}
	shim := legacyProtocolShim(release)
	product.ProtocolPackageID = shim.ID
	// A dual-network protocol keeps the network the template was narrowed to.
	if narrowed := strings.ToUpper(product.Transport); !(strings.EqualFold(release.Transport, "TCP_UDP") && (narrowed == "TCP" || narrowed == "UDP")) {
		product.Transport = release.Transport
	}
	product.PayloadFormat = release.PayloadFormat
	applyProtocolMetadataToProduct(&product, release)
	product.UpdatedAt = binding.UpdatedAt
	if err = s.engine.Repo.SwitchProductProtocol(r.Context(), model.ProtocolSwitch{Product: product, Package: shim, Binding: binding, Expected: expected, RequireUnused: false}); err != nil {
		return binding, err
	}
	s.engine.ProtocolsChanged(tenant)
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
