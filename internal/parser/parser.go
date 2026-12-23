package parser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"iot-platform/internal/model"
)

type Meta struct{ TenantID, ProductID, DeviceID, Protocol, PayloadFormat string }
type Parser interface {
	Name() string
	Version() string
	Match(Meta) bool
	Parse(model.RawMessage) (*model.StandardMessage, error)
}

// ConfigurableParser is implemented by parsers whose field layout is safe to
// describe in a protocol package's JSON config. The executable parser remains
// built into the service; only the mapping/layout is tenant-managed data.
type ConfigurableParser interface {
	ParseWithConfig(model.RawMessage, map[string]any) (*model.StandardMessage, error)
}

// ContextParser is a configurable parser whose work (an external protocol
// worker) can be cancelled with the caller's context.
type ContextParser interface {
	ParseWithContext(context.Context, model.RawMessage, map[string]any) (*model.StandardMessage, error)
}

type Registry struct{ parsers, automatic, storedOnly []Parser }

func NewRegistry(parsers ...Parser) *Registry { return &Registry{parsers: parsers, automatic: parsers} }

// Only the standard envelope is autodetected. Legacy decoders are for stored bindings and replay.
func NewPlatformRegistry(root string) *Registry {
	r := NewRegistry(StandardParser{})
	r.parsers = append(r.parsers, ExternalParser{Root: root})
	r.storedOnly = []Parser{ConfigurableJSONParser{}, ConfigurableHexParser{}, JSONParser{}, PollResponseParser{}, ModbusTCPParser{}, ModbusRTUParser{}, ModbusCoilParser{}}
	return r
}

// ErrNoProtocolBinding means no parser applies to a raw message: its template
// has no published protocol release or package and the payload is not in the
// platform's standard format.
var ErrNoProtocolBinding = errors.New("设备模板未绑定可用的协议版本，且报文不是平台标准格式；请在设备模板中绑定已发布的协议")

func ManagedParserType(name string) bool {
	return name == GoProtocolParserName || name == StandardParserName
}
func (r *Registry) ParseWith(name string, raw model.RawMessage) (*model.StandardMessage, error) {
	return r.ParseVersionWithConfig(name, "", nil, raw)
}
func (r *Registry) ParseWithConfig(name string, config map[string]any, raw model.RawMessage) (*model.StandardMessage, error) {
	return r.ParseVersionWithConfig(name, "", config, raw)
}
func (r *Registry) ParseVersionWithConfig(name, version string, config map[string]any, raw model.RawMessage) (*model.StandardMessage, error) {
	return r.ParseVersionWithConfigContext(context.Background(), name, version, config, raw)
}

func (r *Registry) ParseVersionWithConfigContext(ctx context.Context, name, version string, config map[string]any, raw model.RawMessage) (*model.StandardMessage, error) {
	return parseRegistered(ctx, r.parsers, name, version, config, raw)
}

// ParseStored accepts a parser selected by a persisted binding or replay snapshot only.
func (r *Registry) ParseStored(ctx context.Context, name, version string, config map[string]any, raw model.RawMessage) (*model.StandardMessage, error) {
	if len(r.storedOnly) > 0 && !ManagedParserType(name) {
		return parseRegistered(ctx, r.storedOnly, name, version, config, raw)
	}
	return r.ParseVersionWithConfigContext(ctx, name, version, config, raw)
}

func parseRegistered(ctx context.Context, parsers []Parser, name, version string, config map[string]any, raw model.RawMessage) (*model.StandardMessage, error) {
	for _, p := range parsers {
		if p.Name() != name || version != "" && p.Version() != version {
			continue
		}
		var m *model.StandardMessage
		var err error
		if contextual, ok := p.(ContextParser); ok {
			m, err = contextual.ParseWithContext(ctx, raw, config)
		} else if configurable, ok := p.(ConfigurableParser); ok {
			m, err = configurable.ParseWithConfig(raw, config)
		} else {
			m, err = p.Parse(raw)
		}
		if err != nil {
			return nil, fmt.Errorf("%s@%s: %w", p.Name(), p.Version(), err)
		}
		m.Parser = p.Name()
		m.ParserVersion = p.Version()
		return m, nil
	}
	if version != "" {
		return nil, fmt.Errorf("parser %q version %q is not registered", name, version)
	}
	return nil, fmt.Errorf("parser %q is not registered", name)
}
func (r *Registry) Parse(raw model.RawMessage) (*model.StandardMessage, error) {
	meta := Meta{raw.TenantID, raw.ProductID, raw.DeviceID, raw.Protocol, raw.PayloadFormat}
	for _, p := range r.automatic {
		if p.Match(meta) {
			m, err := p.Parse(raw)
			if err != nil {
				return nil, fmt.Errorf("%s@%s: %w", p.Name(), p.Version(), err)
			}
			m.Parser = p.Name()
			m.ParserVersion = p.Version()
			return m, nil
		}
	}
	return nil, fmt.Errorf("%w（product=%s protocol=%s format=%s）", ErrNoProtocolBinding, raw.ProductID, raw.Protocol, raw.PayloadFormat)
}

type JSONParser struct{}

func (JSONParser) Name() string    { return "custom_json_parser" }
func (JSONParser) Version() string { return "1.0.0" }
func (JSONParser) Match(m Meta) bool {
	return strings.EqualFold(m.PayloadFormat, "json") || strings.EqualFold(m.Protocol, "json") || strings.Contains(m.ProductID, "json")
}
func (JSONParser) Parse(raw model.RawMessage) (*model.StandardMessage, error) {
	var body map[string]any
	if err := json.Unmarshal(raw.Payload, &body); err != nil {
		return nil, err
	}
	messageType := model.PropertyReport
	if v, ok := body["messageType"].(string); ok {
		messageType = model.MessageType(strings.ToUpper(v))
	} else if _, ok := body["event"]; ok {
		messageType = model.EventReport
	} else if _, ok := body["businessStatus"]; ok {
		messageType = model.StateChange
	} else if v, ok := body["alarm"].(bool); ok && v {
		messageType = model.AlarmReport
	}
	props := map[string]any{}
	if v, ok := body["properties"].(map[string]any); ok {
		props = v
	} else {
		for k, v := range body {
			switch k {
			case "messageType", "event", "tags", "timestamp", "alarm":
			default:
				props[k] = v
			}
		}
	}
	tags := map[string]string{}
	if v, ok := body["tags"].(map[string]any); ok {
		for k, x := range v {
			tags[k] = fmt.Sprint(x)
		}
	}
	ts := raw.ReceivedAt
	if v, ok := number(body["timestamp"]); ok {
		ts = int64(v)
	}
	event := map[string]any{}
	if v, ok := body["event"].(map[string]any); ok {
		event = v
	}
	return &model.StandardMessage{MessageID: "msg_" + strings.TrimPrefix(raw.MessageID, "raw_"), RawMessageID: raw.MessageID, TenantID: raw.TenantID, ProductID: raw.ProductID, DeviceID: raw.DeviceID, MessageType: messageType, Timestamp: ts, Properties: props, Event: event, Tags: tags, Raw: map[string]any{"payloadFormat": raw.PayloadFormat, "payload": json.RawMessage(raw.Payload)}}, nil
}

func number(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint64:
		return float64(x), true
	case json.Number:
		n, e := x.Float64()
		return n, e == nil
	case string:
		n, e := strconv.ParseFloat(x, 64)
		return n, e == nil
	}
	return 0, false
}
