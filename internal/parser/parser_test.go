package parser

import (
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

func TestConfigurableJSONParser(t *testing.T) {
	r := NewRegistry(ConfigurableJSONParser{})
	m, err := r.ParseWithConfig("configurable_json_parser", map[string]any{
		"properties": map[string]any{
			"temperature": map[string]any{"path": "$.data.temp", "type": "number", "scale": 0.1},
			"smoke":       "$.data.smoke",
		},
		"tags":          map[string]any{"deviceType": "$.kind"},
		"messageType":   "ALARM_REPORT",
		"timestampPath": "$.occurredAt", "timestampUnit": "s",
	}, model.RawMessage{MessageID: "raw_config_json", TenantID: "t", ProductID: "p", DeviceID: "d", PayloadFormat: "json", Payload: json.RawMessage(`{"data":{"temp":805,"smoke":true},"kind":"smoke","occurredAt":100}`)})
	if err != nil {
		t.Fatal(err)
	}
	if m.MessageType != model.AlarmReport || m.Properties["temperature"] != 80.5 || m.Properties["smoke"] != true || m.Tags["deviceType"] != "smoke" || m.Timestamp != 100000 {
		t.Fatalf("unexpected configurable JSON result: %#v", m)
	}
}

func TestConfigurableHexParser(t *testing.T) {
	r := NewRegistry(ConfigurableHexParser{})
	m, err := r.ParseWithConfig("configurable_hex_parser", map[string]any{
		"startHex": "AA", "endHex": "55", "checksum": "sum8", "checksumStartOffset": 1,
		"fields": []any{map[string]any{"name": "temperature", "offset": 1, "length": 2, "type": "int16", "endian": "little", "scale": 0.1}},
	}, model.RawMessage{MessageID: "raw_config_hex", TenantID: "t", ProductID: "p", DeviceID: "d", PayloadFormat: "hex", Payload: json.RawMessage(`"AA 20 03 00 23 55"`)})
	if err != nil {
		t.Fatal(err)
	}
	if m.Properties["temperature"] != 80.0 {
		t.Fatalf("unexpected configurable hex result: %#v", m.Properties)
	}
}

func TestPlatformRegistryRequiresExplicitLegacyBinding(t *testing.T) {
	r := NewPlatformRegistry(t.TempDir())
	raw := model.RawMessage{Protocol: "custom-hex", PayloadFormat: "hex", Payload: json.RawMessage(`"4040"`)}
	if _, err := r.Parse(raw); err == nil {
		t.Fatal("automatically selected a specialized parser")
	}
	for _, name := range []string{ModbusTCPParserName, ModbusCoilParserName, "javascript_sandbox_parser"} {
		if ManagedParserType(name) {
			t.Fatalf("legacy parser offered for new packages: %s", name)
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

func TestGeneratedHexRejectsInvalidBounds(t *testing.T) {
	raw := model.RawMessage{Payload: json.RawMessage(`"01 02 03"`)}
	for _, config := range []map[string]any{
		{"checksum": "sum8", "checksumStartOffset": -1},
		{"checksum": "sum8", "checksumStartOffset": 9},
		{"fields": []any{map[string]any{"name": "overflow", "offset": int(^uint(0) >> 1), "length": 2, "type": "uint16"}}},
	} {
		if _, err := (ConfigurableHexParser{}).ParseWithConfig(raw, config); err == nil {
			t.Fatal("invalid bounds accepted")
		}
	}
}

func TestGeneratedHexRejectsUnknownChecksum(t *testing.T) {
	// The pressure-history document requires CRC16. A mapping must not
	// silently skip that integrity requirement when the parser lacks it.
	raw := model.RawMessage{Payload: json.RawMessage(`"0146001900050a66da8098000000000023f60b"`)}
	for _, checksum := range []string{"crc16", "crc16-modbus", "sum16", "typo"} {
		t.Run(checksum, func(t *testing.T) {
			config := map[string]any{"checksum": checksum, "fields": []any{map[string]any{"name": "pressure", "offset": 13, "length": 4, "type": "int32", "endian": "big", "scale": 0.01}}}
			if _, err := (ConfigurableHexParser{}).ParseWithConfig(raw, config); err == nil {
				t.Fatal("unsupported checksum was silently ignored")
			}
		})
	}
}
