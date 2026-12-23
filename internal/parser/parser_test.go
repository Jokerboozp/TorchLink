package parser

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"iot-platform/internal/model"
)

func TestJSONParser(t *testing.T) {
	r := NewRegistry(JSONParser{})
	m, err := r.Parse(model.RawMessage{MessageID: "raw_1", TenantID: "t", ProductID: "json_sensor", DeviceID: "d", Protocol: "json", PayloadFormat: "json", ReceivedAt: 1000, Payload: json.RawMessage(`{"properties":{"temperature":82.5,"smoke":true},"tags":{"buildingId":"A"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	if m.Properties["temperature"] != 82.5 || m.Tags["buildingId"] != "A" {
		t.Fatalf("unexpected message: %#v", m)
	}
}

func TestPlatformRegistryOnlyRegistersManagedParsers(t *testing.T) {
	r := NewPlatformRegistry(t.TempDir())
	raw := model.RawMessage{Protocol: "custom-hex", PayloadFormat: "hex", Payload: json.RawMessage(`"4040"`)}
	if _, err := r.Parse(raw); err == nil {
		t.Fatal("automatically selected a specialized parser")
	}
	for _, name := range []string{"modbus_tcp_parser_v2", "modbus_rtu_parser_v2", "modbus_coil_parser", "configurable_json_parser", "configurable_hex_parser", "protocol_read_response_v1", "javascript_sandbox_parser"} {
		if ManagedParserType(name) {
			t.Fatalf("legacy parser offered for new packages: %s", name)
		}
		if _, err := r.ParseVersionWithConfigContext(context.Background(), name, "", nil, raw); err == nil {
			t.Fatalf("legacy parser %s should no longer be registered", name)
		}
	}
}

func TestStandardVersionOneAndLegacy(t *testing.T) {
	for _, tc := range []struct {
		kind, payload string
		valid         bool
	}{
		{"property", `{"id":"1","version":"1.0","timestamp":1000,"data":{"temperature":26.5}}`, true},
		{"event", `{"id":"1","version":"1.0","timestamp":1000,"event":"fire_alarm","data":{"zone":3}}`, true},
		{"state", `{"id":"1","version":"1.0","timestamp":1000,"online":true}`, true},
		{"command-reply", `{"id":"1","version":"1.0","timestamp":1000,"commandId":"c","success":false,"data":{}}`, true},
		{"state", `{"id":"1","timestamp":1000,"data":{"connectionStatus":"CONNECTED"}}`, true},
		{"property", `{"id":"1","version":"2.0","timestamp":1000,"data":{"x":1}}`, false},
		{"event", `{"id":"1","version":"1.0","timestamp":1000,"data":{"zone":3}}`, false},
		{"property", `{"id":"1","id":"2","timestamp":1000,"data":{"x":1}}`, false},
		{"state", `{"id":"1","timestamp":1000,"online":true,"data":{"connectionStatus":"DISCONNECTED"}}`, false},
		{"command-reply", `{"id":"1","timestamp":1000,"commandId":"c","success":"true"}`, false},
		{"property", `{"id":"1","timestamp":999999999999999,"data":{"x":1}}`, false},
		{"property", `{"id":"1","timestamp":1000,"data":{"x":` + strings.Repeat("[", 17) + "1" + strings.Repeat("]", 17) + `}}`, false},
	} {
		t.Run(tc.kind+tc.payload, func(t *testing.T) {
			raw := model.RawMessage{Payload: json.RawMessage(tc.payload), ReceivedAt: 2000, Headers: map[string]string{"messageKind": tc.kind}, TenantID: "trusted", DeviceID: "device"}
			m, err := (StandardParser{}).Parse(raw)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v error=%v", tc.valid, err)
			}
			if !tc.valid && m != nil {
				t.Fatal("invalid input produced business message")
			}
			if tc.valid && (m.TenantID != "trusted" || m.DeviceID != "device" || m.MessageType == model.AlarmReport) {
				t.Fatal("identity or alarm semantics changed")
			}
		})
	}
}
