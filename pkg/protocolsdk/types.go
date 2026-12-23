// Package protocolsdk provides the minimal, zero-dependency Go SDK for writing
// JetLinks-style device protocol packages for the fire-safety IoT platform.
//
// A protocol package implements Protocol (and optionally IngressHandler,
// CommandEncoder, OperationSampler) and calls protocolsdk.Serve(proto) in main.
package protocolsdk

import "encoding/json"

// PropertyDef describes one telemetry property in the product thing model.
type PropertyDef struct {
	Code        string   `json:"code"`
	Name        string   `json:"name"`
	Type        string   `json:"type"` // number | boolean | string | integer
	Unit        string   `json:"unit,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	Description string   `json:"description,omitempty"`
}

// EventDef describes an event reported by devices using this protocol.
type EventDef struct {
	Code        string        `json:"code"`
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Fields      []PropertyDef `json:"fields,omitempty"`
}

// CommandDef describes an outbound command supported by this protocol.
type CommandDef struct {
	Code        string        `json:"code"`
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Params      []PropertyDef `json:"params,omitempty"`
}

// ListenerDefaults suggests default TCP/UDP listener parameters for products
// bound to this protocol package.
type ListenerDefaults struct {
	Network        string `json:"network,omitempty"` // tcp | udp
	DefaultPort    int    `json:"defaultPort,omitempty"`
	IdleTimeoutSec int    `json:"idleTimeoutSec,omitempty"`
	FrameMaxBytes  int    `json:"frameMaxBytes,omitempty"`
}

// Metadata is self-declared by the protocol package and automatically inherited
// by products that bind to this protocol package.
type Metadata struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Version         string            `json:"version"`
	Description     string            `json:"description,omitempty"`
	Transport       string            `json:"transport"`                // MQTT | HTTP | TCP | UDP
	PayloadFormat   string            `json:"payloadFormat"`            // json | hex | text
	DeviceCategory  string            `json:"deviceCategory,omitempty"` // e.g. smoke_detector, water_pressure, electrical_fire
	Properties      []PropertyDef     `json:"properties,omitempty"`
	Events          []EventDef        `json:"events,omitempty"`
	Commands        []CommandDef      `json:"commands,omitempty"`
	DefaultListener *ListenerDefaults `json:"defaultListener,omitempty"`
	FaultCodes      map[string]string `json:"faultCodes,omitempty"`
}

// Context carries raw message and session metadata into Decode/Ingress/Encode.
type Context struct {
	TenantID   string            `json:"tenantId,omitempty"`
	ProductID  string            `json:"productId,omitempty"`
	DeviceID   string            `json:"deviceId,omitempty"`
	MessageID  string            `json:"messageId,omitempty"`
	Topic      string            `json:"topic,omitempty"`
	ReceivedAt int64             `json:"receivedAt,omitempty"`
	Now        int64             `json:"now,omitempty"`
	State      json.RawMessage   `json:"state,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
}

// Message is the normalized output of Decode.
type Message struct {
	MessageType string         `json:"messageType,omitempty"` // PROPERTY_REPORT | ALARM_REPORT | EVENT_REPORT | STATE_CHANGE | COMMAND_REPLY | HEARTBEAT
	DeviceID    string         `json:"deviceId,omitempty"`
	Timestamp   int64          `json:"timestamp,omitempty"`
	Properties  map[string]any `json:"properties,omitempty"`
	Event       map[string]any `json:"event,omitempty"`
	Alarm       map[string]any `json:"alarm,omitempty"`
	Tags        map[string]any `json:"tags,omitempty"`
}

// Child represents a sub-device frame extracted from a gateway ingress frame.
type Child struct {
	Address string `json:"address"`
	Type    string `json:"type,omitempty"`
	Name    string `json:"name,omitempty"`
	Payload []byte `json:"-"`
}

// Frame is the result of TCP/UDP stream framing (Ingress) or command encoding (Encode).
type Frame struct {
	Consumed      int             `json:"consumed,omitempty"`
	NeedMore      bool            `json:"needMore,omitempty"`
	Skip          bool            `json:"skip,omitempty"`
	DeviceID      string          `json:"deviceId,omitempty"`
	DeviceName    string          `json:"deviceName,omitempty"`
	Reply         []byte          `json:"-"`
	State         json.RawMessage `json:"state,omitempty"`
	CorrelationID string          `json:"correlationId,omitempty"`
	Children      []Child         `json:"-"`
}

// Command is an outbound command passed to CommandEncoder.Encode.
type Command struct {
	DeviceID string         `json:"deviceId,omitempty"`
	Name     string         `json:"name,omitempty"`
	Params   map[string]any `json:"params,omitempty"`
}

// Sample is a built-in decode verification sample executed on package upload.
type Sample struct {
	Name               string         `json:"name"`
	Payload            any            `json:"payload"` // JSON object/string or hex string for binary payloads
	PayloadFormat      string         `json:"payloadFormat,omitempty"`
	DeviceID           string         `json:"deviceId,omitempty"`
	ExpectedType       string         `json:"expectedType,omitempty"`
	ExpectedProperties map[string]any `json:"expectedProperties,omitempty"`
}

// OperationSample is a built-in ingress/encode verification sample executed on upload.
type OperationSample struct {
	Name            string         `json:"name"`
	Operation       string         `json:"operation"` // ingress | encode
	Data            string         `json:"data,omitempty"`
	Command         map[string]any `json:"command,omitempty"`
	ExpectedDevice  string         `json:"expectedDeviceId,omitempty"`
	ExpectedConsume int            `json:"expectedConsumed,omitempty"`
	ExpectedReply   string         `json:"expectedReply,omitempty"`
}

// Protocol is the required interface every Go protocol package must implement.
type Protocol interface {
	Meta() Metadata
	Decode(raw []byte, ctx Context) (Message, error)
	Samples() []Sample
}

// IngressHandler is an optional interface for TCP/UDP stream framing & device identification.
type IngressHandler interface {
	Ingress(buf []byte, ctx Context) (Frame, error)
}

// CommandEncoder is an optional interface for encoding outbound device commands.
type CommandEncoder interface {
	Encode(cmd Command, ctx Context) (Frame, error)
}

// OperationSampler is an optional interface providing ingress/encode verification samples.
type OperationSampler interface {
	OperationSamples() []OperationSample
}
