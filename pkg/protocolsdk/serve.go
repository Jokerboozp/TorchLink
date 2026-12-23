package protocolsdk

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// workerRequest matches internal/protocolworker.Request (go-protocol-v2 wire format).
type workerRequest struct {
	RequestID string          `json:"requestId,omitempty"`
	DeviceID  string          `json:"deviceId,omitempty"`
	Version   int             `json:"version"`
	Operation string          `json:"operation"`
	Raw       *rawMessageWire `json:"raw,omitempty"`
	Data      string          `json:"data,omitempty"`
	State     json.RawMessage `json:"state,omitempty"`
	Command   map[string]any  `json:"command,omitempty"`
	Now       int64           `json:"now,omitempty"`
}

type rawMessageWire struct {
	MessageID     string            `json:"messageId"`
	TenantID      string            `json:"tenantId"`
	ProductID     string            `json:"productId"`
	DeviceID      string            `json:"deviceId"`
	Protocol      string            `json:"protocol"`
	PayloadFormat string            `json:"payloadFormat"`
	Topic         string            `json:"topic,omitempty"`
	ReceivedAt    int64             `json:"receivedAt"`
	Payload       json.RawMessage   `json:"payload"`
	Headers       map[string]string `json:"headers,omitempty"`
}

type childWire struct {
	Address string `json:"address"`
	Type    string `json:"type,omitempty"`
	Name    string `json:"name,omitempty"`
	Payload string `json:"payload,omitempty"`
}

type standardMessageWire struct {
	MessageID     string            `json:"messageId"`
	RawMessageID  string            `json:"rawMessageId"`
	TenantID      string            `json:"tenantId"`
	ProductID     string            `json:"productId"`
	DeviceID      string            `json:"deviceId"`
	MessageType   string            `json:"messageType"`
	Timestamp     int64             `json:"timestamp"`
	Properties    map[string]any    `json:"properties,omitempty"`
	Event         map[string]any    `json:"event,omitempty"`
	Alarm         map[string]any    `json:"alarm,omitempty"`
	Tags          map[string]string `json:"tags,omitempty"`
	Parser        string            `json:"parser,omitempty"`
	ParserVersion string            `json:"parserVersion,omitempty"`
}

type workerResponse struct {
	RequestID       string               `json:"requestId,omitempty"`
	Children        []childWire          `json:"children,omitempty"`
	Error           string               `json:"error,omitempty"`
	Consumed        int                  `json:"consumed,omitempty"`
	NeedMore        bool                 `json:"needMore,omitempty"`
	Skip            bool                 `json:"skip,omitempty"`
	DeviceID        string               `json:"deviceId,omitempty"`
	DeviceName      string               `json:"deviceName,omitempty"`
	Reply           string               `json:"reply,omitempty"`
	State           json.RawMessage      `json:"state,omitempty"`
	CorrelationID   string               `json:"correlationId,omitempty"`
	StandardMessage *standardMessageWire `json:"standardMessage,omitempty"`
}

// Manifest is emitted by `describe` and packaged into manifest.json by proto-pack.
type Manifest struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Version          string            `json:"version"`
	Description      string            `json:"description,omitempty"`
	Runtime          string            `json:"runtime"`
	Transport        string            `json:"transport"`
	PayloadFormat    string            `json:"payloadFormat"`
	DeviceCategory   string            `json:"deviceCategory,omitempty"`
	Capabilities     []string          `json:"capabilities"`
	Properties       []PropertyDef     `json:"properties,omitempty"`
	Events           []EventDef        `json:"events,omitempty"`
	Commands         []CommandDef      `json:"commands,omitempty"`
	DefaultListener  *ListenerDefaults `json:"defaultListener,omitempty"`
	FaultCodes       map[string]string `json:"faultCodes,omitempty"`
	Samples          []Sample          `json:"samples,omitempty"`
	OperationSamples []OperationSample `json:"operationSamples,omitempty"`
	Entrypoints      map[string]string `json:"entrypoints,omitempty"`
	Checksums        map[string]string `json:"checksums,omitempty"`
}

// Describe builds the self-describing manifest for p.
func Describe(p Protocol) Manifest {
	meta := p.Meta()
	caps := []string{"decode"}
	if _, ok := p.(IngressHandler); ok {
		caps = append(caps, "ingress")
	}
	if _, ok := p.(CommandEncoder); ok {
		caps = append(caps, "encode")
	}
	var opSamples []OperationSample
	if s, ok := p.(OperationSampler); ok {
		opSamples = s.OperationSamples()
	}
	transport := strings.ToUpper(strings.TrimSpace(meta.Transport))
	if transport == "" {
		transport = "MQTT"
	}
	format := strings.ToLower(strings.TrimSpace(meta.PayloadFormat))
	if format == "" {
		format = "json"
	}
	return Manifest{
		ID:               meta.ID,
		Name:             meta.Name,
		Version:          meta.Version,
		Description:      meta.Description,
		Runtime:          "go-protocol-v2",
		Transport:        transport,
		PayloadFormat:    format,
		DeviceCategory:   meta.DeviceCategory,
		Capabilities:     caps,
		Properties:       meta.Properties,
		Events:           meta.Events,
		Commands:         meta.Commands,
		DefaultListener:  meta.DefaultListener,
		FaultCodes:       meta.FaultCodes,
		Samples:          p.Samples(),
		OperationSamples: opSamples,
	}
}

// Serve runs the protocol package entrypoint. Call it directly from main().
func Serve(p Protocol) {
	if (len(os.Args) > 1 && os.Args[1] == "describe") || strings.EqualFold(os.Getenv("IOT_PROTOCOL_WORKER_MODE"), "describe") {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(Describe(p)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if strings.EqualFold(os.Getenv("IOT_PROTOCOL_WORKER_MODE"), "serve") {
		if err := serveStream(p, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	// One-shot stdin/stdout invocation.
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	resp := handleLine(p, bytes.TrimSpace(data))
	out, _ := json.Marshal(resp)
	_, _ = os.Stdout.Write(append(out, '\n'))
	if resp.Error != "" {
		os.Exit(1)
	}
}

func serveStream(p Protocol, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		resp := handleLine(p, line)
		encoded, err := json.Marshal(resp)
		if err != nil {
			encoded, _ = json.Marshal(workerResponse{Error: err.Error()})
		}
		if _, err := out.Write(append(encoded, '\n')); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func handleLine(p Protocol, line []byte) workerResponse {
	var req workerRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return workerResponse{Error: "invalid request json: " + err.Error()}
	}
	op := strings.TrimSpace(req.Operation)
	if op == "" && req.Raw != nil {
		op = "decode"
	}
	var resp workerResponse
	switch op {
	case "decode":
		resp = handleDecode(p, req)
	case "ingress":
		resp = handleIngress(p, req)
	case "encode":
		resp = handleEncode(p, req)
	default:
		resp = workerResponse{Error: "unsupported operation: " + op}
	}
	resp.RequestID = req.RequestID
	return resp
}

func handleDecode(p Protocol, req workerRequest) workerResponse {
	if req.Raw == nil {
		return workerResponse{Error: "decode requires raw message"}
	}
	rawBytes, err := extractPayloadBytes(req.Raw.Payload, req.Raw.PayloadFormat)
	if err != nil {
		return workerResponse{Error: err.Error()}
	}
	ctx := Context{
		TenantID:   req.Raw.TenantID,
		ProductID:  req.Raw.ProductID,
		DeviceID:   req.Raw.DeviceID,
		MessageID:  req.Raw.MessageID,
		Topic:      req.Raw.Topic,
		ReceivedAt: req.Raw.ReceivedAt,
		Now:        req.Now,
		State:      req.State,
		Headers:    req.Raw.Headers,
	}
	msg, err := p.Decode(rawBytes, ctx)
	if err != nil {
		return workerResponse{Error: err.Error()}
	}
	meta := p.Meta()
	msgType := strings.TrimSpace(msg.MessageType)
	if msgType == "" {
		if len(msg.Alarm) > 0 {
			msgType = "ALARM_REPORT"
		} else if len(msg.Event) > 0 {
			msgType = "EVENT_REPORT"
		} else {
			msgType = "PROPERTY_REPORT"
		}
	}
	deviceID := strings.TrimSpace(msg.DeviceID)
	if deviceID == "" {
		deviceID = req.Raw.DeviceID
	}
	ts := msg.Timestamp
	if ts == 0 {
		ts = req.Raw.ReceivedAt
	}
	event := msg.Event
	if len(msg.Alarm) > 0 {
		if event == nil {
			event = map[string]any{}
		}
		for k, v := range msg.Alarm {
			event[k] = v
		}
		if at, ok := msg.Alarm["alarmType"]; ok && event["type"] == nil {
			event["type"] = at
		}
	}
	return workerResponse{
		StandardMessage: &standardMessageWire{
			MessageID:     "msg_" + strings.TrimPrefix(req.Raw.MessageID, "raw_"),
			RawMessageID:  req.Raw.MessageID,
			TenantID:      req.Raw.TenantID,
			ProductID:     req.Raw.ProductID,
			DeviceID:      deviceID,
			MessageType:   msgType,
			Timestamp:     ts,
			Properties:    msg.Properties,
			Event:         event,
			Alarm:         msg.Alarm,
			Tags:          stringifyTags(msg.Tags),
			Parser:        meta.ID,
			ParserVersion: meta.Version,
		},
	}
}

func stringifyTags(tags map[string]any) map[string]string {
	if len(tags) == 0 {
		return nil
	}
	out := make(map[string]string, len(tags))
	for k, v := range tags {
		if v == nil {
			continue
		}
		if s, ok := v.(string); ok {
			out[k] = s
		} else {
			out[k] = fmt.Sprint(v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func handleIngress(p Protocol, req workerRequest) workerResponse {
	h, ok := p.(IngressHandler)
	if !ok {
		return workerResponse{Error: "protocol does not implement IngressHandler"}
	}
	buf, err := hex.DecodeString(strings.TrimSpace(req.Data))
	if err != nil {
		return workerResponse{Error: "invalid hex data: " + err.Error()}
	}
	frame, err := h.Ingress(buf, Context{DeviceID: req.DeviceID, Now: req.Now, State: req.State})
	if err != nil {
		return workerResponse{Error: err.Error()}
	}
	var children []childWire
	for _, ch := range frame.Children {
		children = append(children, childWire{
			Address: ch.Address,
			Type:    ch.Type,
			Name:    ch.Name,
			Payload: hex.EncodeToString(ch.Payload),
		})
	}
	return workerResponse{
		Consumed:      frame.Consumed,
		NeedMore:      frame.NeedMore,
		Skip:          frame.Skip,
		DeviceID:      frame.DeviceID,
		DeviceName:    frame.DeviceName,
		Reply:         hex.EncodeToString(frame.Reply),
		State:         frame.State,
		CorrelationID: frame.CorrelationID,
		Children:      children,
	}
}

func handleEncode(p Protocol, req workerRequest) workerResponse {
	enc, ok := p.(CommandEncoder)
	if !ok {
		return workerResponse{Error: "protocol does not implement CommandEncoder"}
	}
	name, _ := req.Command["name"].(string)
	if name == "" {
		name, _ = req.Command["command"].(string)
	}
	if name == "" {
		name, _ = req.Command["type"].(string)
	}
	frame, err := enc.Encode(Command{
		DeviceID: req.DeviceID,
		Name:     name,
		Params:   req.Command,
	}, Context{DeviceID: req.DeviceID, Now: req.Now, State: req.State})
	if err != nil {
		return workerResponse{Error: err.Error()}
	}
	return workerResponse{
		Reply:         hex.EncodeToString(frame.Reply),
		State:         frame.State,
		CorrelationID: frame.CorrelationID,
	}
}

func extractPayloadBytes(payload json.RawMessage, format string) ([]byte, error) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if strings.EqualFold(format, "hex") {
		var hexStr string
		if err := json.Unmarshal(trimmed, &hexStr); err == nil {
			hexStr = strings.ReplaceAll(strings.TrimSpace(hexStr), " ", "")
			return hex.DecodeString(hexStr)
		}
		return hex.DecodeString(strings.ReplaceAll(string(trimmed), " ", ""))
	}
	if strings.EqualFold(format, "text") {
		var str string
		if err := json.Unmarshal(trimmed, &str); err == nil {
			return []byte(str), nil
		}
	}
	return trimmed, nil
}
