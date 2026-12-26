package core

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"iot-platform/internal/model"
)

var ruleFieldPattern = regexp.MustCompile(`^(properties\.|tags\.|event\.)?[A-Za-z_][A-Za-z0-9_.-]*$`)

func (e *Engine) ValidateRuleDraft(ctx context.Context, rule model.AlarmRule) ([]string, []string, error) {
	return e.ValidateRuleDraftWithExisting(ctx, rule, nil)
}

func (e *Engine) ValidateRuleDraftWithExisting(ctx context.Context, rule model.AlarmRule, existing []model.AlarmRule) ([]string, []string, error) {
	if strings.TrimSpace(rule.Name) == "" || strings.TrimSpace(rule.AlarmType) == "" {
		return nil, nil, fmt.Errorf("rule schema: name and alarmType are required")
	}
	if !map[string]bool{"CRITICAL": true, "HIGH": true, "MEDIUM": true, "LOW": true, "INFO": true}[strings.ToUpper(rule.Level)] {
		return nil, nil, fmt.Errorf("rule schema: invalid level %q", rule.Level)
	}
	if rule.Match != "" && !strings.EqualFold(rule.Match, "all") && !strings.EqualFold(rule.Match, "any") {
		return nil, nil, fmt.Errorf("rule schema: match must be all or any")
	}
	if rule.DurationSeconds < 0 {
		return nil, nil, fmt.Errorf("rule schema: durationSeconds cannot be negative")
	}
	if rule.CooldownSeconds < 0 || rule.CooldownSeconds > 7*24*3600 {
		return nil, nil, fmt.Errorf("rule schema: cooldownSeconds must be between 0 and 604800")
	}
	if strings.TrimSpace(rule.ActiveStart) != "" || strings.TrimSpace(rule.ActiveEnd) != "" {
		if _, ok := parseHHMM(rule.ActiveStart); !ok {
			return nil, nil, fmt.Errorf("rule schema: activeStart must be HH:MM")
		}
		if _, ok := parseHHMM(rule.ActiveEnd); !ok {
			return nil, nil, fmt.Errorf("rule schema: activeEnd must be HH:MM")
		}
	}
	if len(rule.Actions) > 4 {
		return nil, nil, fmt.Errorf("rule actions cannot exceed 4")
	}
	allowedPages := map[string]bool{
		"dashboard":   true,
		"floorplan":   true,
		"devices":     true,
		"products":    true,
		"protocols":   true,
		"integration": true,
		"alarms":      true,
		"inspection":  true,
		"raw":         true,
		"rules":       true,
		"knowledge":   true,
		"ai":          true,
	}
	for _, action := range rule.Actions {
		actType := strings.ToUpper(strings.TrimSpace(action.Type))
		switch actType {
		case "OPEN_PAGE":
			if !allowedPages[strings.ToLower(strings.TrimSpace(action.Page))] {
				return nil, nil, fmt.Errorf("OPEN_PAGE action page %q is not allowed", action.Page)
			}
		case "DISABLE_DEVICE", "QUERY_DEVICE", "LOCATE_FLOORPLAN":
			if len(strings.TrimSpace(action.DeviceID)) > 128 {
				return nil, nil, fmt.Errorf("%s action deviceId is too long", actType)
			}
		case "TRIGGER_AI_DIAGNOSIS", "CAPTURE_CAMERA_SNAPSHOT":
			// No extra parameters required; operates on the triggered alarm.
		case "MAINTENANCE_SILENCE":
			if len(strings.TrimSpace(action.DeviceID)) > 128 {
				return nil, nil, fmt.Errorf("MAINTENANCE_SILENCE action deviceId is too long")
			}
			if action.DurationMinutes < 0 || action.DurationMinutes > 7*24*60 {
				return nil, nil, fmt.Errorf("MAINTENANCE_SILENCE action durationMinutes must be between 0 and 10080")
			}
		case "DOWNLOAD_LOGS", "OPEN_RAW_WINDOW", "SNAPSHOT_EVIDENCE":
			if len(strings.TrimSpace(action.DeviceID)) > 128 {
				return nil, nil, fmt.Errorf("%s action deviceId is too long", actType)
			}
			if action.WindowMinutes < 0 || action.WindowMinutes > 7*24*60 {
				return nil, nil, fmt.Errorf("%s action windowMinutes must be between 0 and 10080", actType)
			}
		default:
			return nil, nil, fmt.Errorf("rule action type %q is not allowed", action.Type)
		}
	}
	if len(rule.Conditions) == 0 && strings.TrimSpace(rule.Expression) == "" {
		return nil, nil, fmt.Errorf("rule schema: conditions or expression is required")
	}
	allowedOps := map[string]bool{"eq": true, "==": true, "ne": true, "!=": true, ">": true, "gt": true, ">=": true, "gte": true, "<": true, "lt": true, "<=": true, "lte": true, "contains": true, "in": true, "exists": true}
	for _, c := range append(append([]model.RuleCondition{}, rule.Conditions...), rule.Recovery...) {
		if !ruleFieldPattern.MatchString(c.Field) {
			return nil, nil, fmt.Errorf("thing-model field %q is invalid", c.Field)
		}
		if strings.EqualFold(c.Operator, "in") && reflect.ValueOf(c.Value).Kind() != reflect.Slice {
			return nil, nil, fmt.Errorf("in 条件必须使用数组")
		}
		if !allowedOps[strings.ToLower(c.Operator)] {
			return nil, nil, fmt.Errorf("operator %q is not allowed", c.Operator)
		}
	}
	if rule.Expression != "" {
		if err := ValidateGengineExpression(rule.Expression); err != nil {
			return nil, nil, err
		}
	}
	warnings := []string{}
	if rule.ProductID != "" {
		product, err := e.Repo.GetProduct(ctx, rule.TenantID, rule.ProductID)
		if err != nil {
			return nil, nil, fmt.Errorf("thing-model product %q does not exist", rule.ProductID)
		}
		fields := productFields(product)
		if len(fields) > 0 {
			for _, c := range append(append([]model.RuleCondition{}, rule.Conditions...), rule.Recovery...) {
				// Tags come from the platform and the protocol, not the thing model.
				if strings.HasPrefix(c.Field, "tags.") {
					continue
				}
				field := strings.TrimPrefix(strings.TrimPrefix(c.Field, "properties."), "event.")
				if !fields[field] {
					return nil, nil, fmt.Errorf("字段 %q 未在设备模板 %s 的物模型中声明", field, product.ID)
				}
			}
		} else {
			warnings = append(warnings, "产品未声明物模型字段，已完成字段语法校验，启用前需人工核对")
		}
	}
	if existing == nil {
		var err error
		existing, err = e.Repo.ListRules(ctx, rule.TenantID)
		if err != nil {
			return nil, nil, err
		}
	}
	conflicts := []string{}
	for _, other := range existing {
		if other.ID == rule.ID || other.ProductID != rule.ProductID {
			continue
		}
		sameConditions := len(rule.Conditions) > 0 && reflect.DeepEqual(other.Conditions, rule.Conditions)
		sameExpr := rule.Expression != "" && other.Expression == rule.Expression
		if sameExpr || sameConditions {
			conflicts = append(conflicts, fmt.Sprintf("与规则 %s(%s) 的触发条件重复", other.Name, other.ID))
		}
		if other.AlarmType == rule.AlarmType && other.Level != rule.Level && (sameExpr || sameConditions) {
			conflicts = append(conflicts, fmt.Sprintf("与规则 %s(%s) 的等级配置冲突", other.Name, other.ID))
		}
	}
	return warnings, conflicts, nil
}

func productFields(product model.Product) map[string]bool {
	out := map[string]bool{}
	for _, field := range RuleFields(product) {
		out[field.Field] = true
	}
	for _, key := range []string{"properties", "fields", "telemetry"} {
		switch v := product.Metadata[key].(type) {
		case []any:
			for _, item := range v {
				switch x := item.(type) {
				case string:
					out[x] = true
				case map[string]any:
					if id, ok := x["id"].(string); ok {
						out[id] = true
					}
					if code, ok := x["code"].(string); ok {
						out[code] = true
					}
				}
			}
		case map[string]any:
			for field := range v {
				out[field] = true
			}
		}
	}
	return out
}

// RuleField is a field a rule condition may use, from the product's thing
// model: properties, events and event fields.
type RuleField struct {
	Field     string   `json:"field"`
	Name      string   `json:"name,omitempty"`
	Kind      string   `json:"kind"`
	DataType  string   `json:"dataType,omitempty"`
	Unit      string   `json:"unit,omitempty"`
	Min       *float64 `json:"min,omitempty"`
	Max       *float64 `json:"max,omitempty"`
	AlarmLow  *float64 `json:"alarmLow,omitempty"`
	AlarmHigh *float64 `json:"alarmHigh,omitempty"`
}

// RuleFields lists the thing-model fields of product for the rule editor.
func RuleFields(product model.Product) []RuleField {
	out := []RuleField{}
	if product.ThingModel == nil {
		return out
	}
	for _, f := range product.ThingModel.Properties {
		out = append(out, RuleField{Field: f.Identifier, Name: f.Name, Kind: "property", DataType: f.DataType, Unit: f.Unit, Min: f.Min, Max: f.Max, AlarmLow: f.AlarmLow, AlarmHigh: f.AlarmHigh})
	}
	for _, event := range product.ThingModel.Events {
		out = append(out, RuleField{Field: event.Identifier, Name: event.Name, Kind: "event"})
		for _, f := range event.Fields {
			out = append(out, RuleField{Field: f.Identifier, Name: f.Name, Kind: "eventField", DataType: f.DataType, Unit: f.Unit, Min: f.Min, Max: f.Max, AlarmLow: f.AlarmLow, AlarmHigh: f.AlarmHigh})
		}
	}
	return out
}
