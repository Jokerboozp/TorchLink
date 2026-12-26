package gb28181

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestEncodePTZCommandAndChecksum(t *testing.T) {
	cases := []struct {
		cmd     string
		speed   int
		wantCmd byte
	}{
		{"up", 128, 0x08},
		{"down", 64, 0x04},
		{"left", 96, 0x02},
		{"right", 255, 0x01},
		{"zoom_in", 160, 0x10},
		{"zoom_out", 80, 0x20},
		{"stop", 128, 0x00},
	}
	for _, tc := range cases {
		got, err := EncodePTZCommand(tc.cmd, tc.speed)
		if err != nil {
			t.Fatalf("cmd=%s failed: %v", tc.cmd, err)
		}
		if len(got) != 16 {
			t.Fatalf("cmd=%s expected 16 hex chars, got %q", tc.cmd, got)
		}
		raw, err := hex.DecodeString(got)
		if err != nil || len(raw) != 8 {
			t.Fatalf("invalid hex %q: %v", got, err)
		}
		if raw[0] != 0xA5 || raw[1] != 0x0F || raw[2] != 0x01 || raw[3] != tc.wantCmd {
			t.Fatalf("cmd=%s unexpected bytes %X", tc.cmd, raw)
		}
		var sum byte
		for i := 0; i < 7; i++ {
			sum += raw[i]
		}
		if raw[7] != sum {
			t.Fatalf("cmd=%s bad checksum: got %02X want %02X", tc.cmd, raw[7], sum)
		}
	}
	if _, err := EncodePTZCommand("invalid", 100); err == nil {
		t.Fatal("expected error for invalid PTZ command")
	}
}

func TestPlaybackSDPAndRecordInfoDecode(t *testing.T) {
	sdp := string(BuildPlaybackSDP("34020000001320000001", "192.168.1.10", 30002, true, "1200000001", 1700000000, 1700003600))
	for _, want := range []string{"s=Playback", "u=34020000001320000001:0", "t=1700000000 1700003600", "y=1200000001"} {
		if !strings.Contains(sdp, want) {
			t.Fatalf("playback SDP missing %q:\n%s", want, sdp)
		}
	}
	xmlBody := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Response>
  <CmdType>RecordInfo</CmdType>
  <SN>42</SN>
  <DeviceID>34020000001320000001</DeviceID>
  <SumNum>1</SumNum>
  <RecordList Num="1">
    <Item>
      <DeviceID>34020000001320000001</DeviceID>
      <Name>ch1</Name>
      <StartTime>2026-12-26T08:00:00</StartTime>
      <EndTime>2026-12-26T09:00:00</EndTime>
      <Type>time</Type>
    </Item>
  </RecordList>
</Response>`)
	env, err := DecodeMANSCDP(xmlBody)
	if err != nil {
		t.Fatal(err)
	}
	if env.CmdType != "RecordInfo" || env.SumNum != 1 || len(env.RecordList) != 1 || env.RecordList[0].StartTime != "2026-12-26T08:00:00" {
		t.Fatalf("unexpected decoded RecordInfo: %+v", env)
	}
}
