package main

import (
	"encoding/hex"
	"testing"

	"iot-platform/pkg/protocolsdk"
)

func TestFireModbusTCPSamplesAndCommands(t *testing.T) {
	p := fireModbusTCP{}
	if meta := p.Meta(); meta.ID == "" || len(meta.FaultCodes) == 0 || len(meta.Properties) == 0 {
		t.Fatalf("incomplete metadata: %+v", meta)
	}
	for _, s := range p.Samples() {
		payloadHex, _ := s.Payload.(string)
		raw, err := hex.DecodeString(payloadHex)
		if err != nil {
			t.Fatalf("sample %s invalid hex: %v", s.Name, err)
		}
		frame, err := p.Ingress(raw, protocolsdk.Context{})
		if err != nil || frame.Consumed != len(raw) || frame.DeviceID != s.DeviceID {
			t.Fatalf("sample %s ingress got %+v err=%v", s.Name, frame, err)
		}
		msg, err := p.Decode(raw, protocolsdk.Context{DeviceID: s.DeviceID})
		if err != nil {
			t.Fatalf("sample %s decode failed: %v", s.Name, err)
		}
		if msg.MessageType != s.ExpectedType {
			t.Fatalf("sample %s type=%s want %s", s.Name, msg.MessageType, s.ExpectedType)
		}
		for k, want := range s.ExpectedProperties {
			if got := msg.Properties[k]; got != want {
				t.Fatalf("sample %s prop %s=%v want %v", s.Name, k, got, want)
			}
		}
	}
	for _, action := range []string{"poll", "mute", "reset"} {
		out, err := p.Encode(protocolsdk.Command{Name: action, Params: map[string]any{"unitId": float64(2)}}, protocolsdk.Context{})
		if err != nil || len(out.Reply) != 12 {
			t.Fatalf("encode %s got len=%d err=%v", action, len(out.Reply), err)
		}
	}
}
