package main

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"

	"iot-platform/pkg/protocolsdk"
)

// Frame format (10 bytes):
// [0..1] Header: 0xAA 0x55
// [2..5] DeviceID uint32 big-endian -> "hydrant-<id>"
// [6..7] Pressure (0.1 kPa) uint16 big-endian
// [8]    Battery % uint8
// [9]    Flags (bit0=valve_open, bit1=low_pressure_fault)
type waterPressureProtocol struct{}

func ptr(v float64) *float64 { return &v }

func (waterPressureProtocol) Meta() protocolsdk.Metadata {
	return protocolsdk.Metadata{
		ID:             "fire-water-pressure-tcp",
		Name:           "消防管网水压 TCP 二进制协议包",
		Version:        "1.0.0",
		Description:    "消火栓与喷淋管网压力监测终端 TCP 二进制帧协议包",
		Transport:      "TCP",
		PayloadFormat:  "hex",
		DeviceCategory: "water_pressure",
		Properties: []protocolsdk.PropertyDef{
			{Code: "pressure_kpa", Name: "管网水压", Type: "number", Unit: "kPa", Min: ptr(0), Max: ptr(2500)},
			{Code: "battery_pct", Name: "电池电量", Type: "number", Unit: "%", Min: ptr(0), Max: ptr(100)},
			{Code: "valve_open", Name: "阀门开启", Type: "boolean"},
			{Code: "fault_code", Name: "故障码", Type: "string"},
		},
		FaultCodes: map[string]string{
			"W01": "管网失压或静压过低，请排查管网微漏、末端试水阀或稳压泵状态",
			"W02": "压力传感器读数异常，请检查接线及传感器量程",
		},
	}
}

func (waterPressureProtocol) Ingress(buf []byte, _ protocolsdk.Context) (protocolsdk.Frame, error) {
	if len(buf) < 10 {
		return protocolsdk.Frame{NeedMore: true}, nil
	}
	if buf[0] != 0xAA || buf[1] != 0x55 {
		return protocolsdk.Frame{}, errors.New("invalid frame header")
	}
	devNum := binary.BigEndian.Uint32(buf[2:6])
	return protocolsdk.Frame{
		Consumed: 10,
		DeviceID: fmt.Sprintf("hydrant-%d", devNum),
		Reply:    []byte{0xAA, 0x55, 0x06},
	}, nil
}

func (waterPressureProtocol) Decode(raw []byte, ctx protocolsdk.Context) (protocolsdk.Message, error) {
	if len(raw) < 10 || raw[0] != 0xAA || raw[1] != 0x55 {
		return protocolsdk.Message{}, errors.New("invalid water pressure frame")
	}
	devNum := binary.BigEndian.Uint32(raw[2:6])
	pressure := float64(binary.BigEndian.Uint16(raw[6:8])) / 10.0
	battery := int(raw[8])
	valveOpen := (raw[9] & 0x01) != 0
	lowPressure := (raw[9] & 0x02) != 0

	props := map[string]any{
		"pressure_kpa": pressure,
		"battery_pct":  battery,
		"valve_open":   valveOpen,
	}
	msg := protocolsdk.Message{
		DeviceID:    fmt.Sprintf("hydrant-%d", devNum),
		MessageType: "PROPERTY_REPORT",
		Properties:  props,
	}
	if lowPressure || pressure < 100.0 {
		props["fault_code"] = "W01"
		msg.MessageType = "ALARM_REPORT"
		msg.Alarm = map[string]any{
			"alarmType": "LOW_WATER_PRESSURE",
			"level":     "HIGH",
			"content":   fmt.Sprintf("管网水压过低：%.1f kPa", pressure),
		}
	}
	return msg, nil
}

func (waterPressureProtocol) Samples() []protocolsdk.Sample {
	// Device 1001 (0x000003E9), Pressure 450.0 kPa (4500 = 0x1194), Battery 92 (0x5C), Flags 0x00
	normal := hex.EncodeToString([]byte{0xAA, 0x55, 0x00, 0x00, 0x03, 0xE9, 0x11, 0x94, 0x5C, 0x00})
	// Device 1001, Pressure 50.0 kPa (500 = 0x01F4), Battery 90 (0x5A), Flags 0x02
	low := hex.EncodeToString([]byte{0xAA, 0x55, 0x00, 0x00, 0x03, 0xE9, 0x01, 0xF4, 0x5A, 0x02})
	return []protocolsdk.Sample{
		{
			Name:               "正常管网静压",
			Payload:            normal,
			PayloadFormat:      "hex",
			ExpectedType:       "PROPERTY_REPORT",
			ExpectedProperties: map[string]any{"pressure_kpa": 450.0, "battery_pct": 92.0},
		},
		{
			Name:               "管网失压告警",
			Payload:            low,
			PayloadFormat:      "hex",
			ExpectedType:       "ALARM_REPORT",
			ExpectedProperties: map[string]any{"pressure_kpa": 50.0, "fault_code": "W01"},
		},
	}
}

func (waterPressureProtocol) OperationSamples() []protocolsdk.OperationSample {
	normal := hex.EncodeToString([]byte{0xAA, 0x55, 0x00, 0x00, 0x03, 0xE9, 0x11, 0x94, 0x5C, 0x00})
	return []protocolsdk.OperationSample{
		{
			Name:            "TCP 分帧与设备识别",
			Operation:       "ingress",
			Data:            normal,
			ExpectedDevice:  "hydrant-1001",
			ExpectedConsume: 10,
			ExpectedReply:   "aa5506",
		},
	}
}

func main() {
	protocolsdk.Serve(waterPressureProtocol{})
}
