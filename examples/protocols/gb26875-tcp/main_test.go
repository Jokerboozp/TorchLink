package main

import (
	"encoding/hex"
	"testing"

	"iot-platform/pkg/protocolsdk"
)

func TestGB26875SamplesAndFraming(t *testing.T) {
	p := gb26875Protocol{}
	if meta := p.Meta(); meta.ID == "" || len(meta.FaultCodes) == 0 || len(meta.Properties) == 0 {
		t.Fatalf("incomplete metadata: %+v", meta)
	}
	for _, s := range p.Samples() {
		payloadHex, _ := s.Payload.(string)
		raw, err := hex.DecodeString(payloadHex)
		if err != nil {
			t.Fatalf("sample %s invalid hex: %v", s.Name, err)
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

	// Verify checksum mismatch replies 0x06 (deny) and skips corrupted frame.
	hbHex, _, _, _ := sampleFrames()
	corrupt, _ := hex.DecodeString(hbHex)
	corrupt[len(corrupt)-3] ^= 0xFF
	frame, err := p.Ingress(corrupt, protocolsdk.Context{})
	if err != nil {
		t.Fatalf("corrupt frame ingress err: %v", err)
	}
	if !frame.Skip || frame.Consumed != len(corrupt) || len(frame.Reply) < 27 || frame.Reply[26] != 0x06 {
		t.Fatalf("expected 0x06 deny reply on bad checksum, got %+v", frame)
	}
}
