package main

import (
	"encoding/json"
	"fmt"

	"iot-platform/pkg/protocolsdk"
)

type smokeDetectorProtocol struct{}

func ptr(v float64) *float64 { return &v }

func (smokeDetectorProtocol) Meta() protocolsdk.Metadata {
	return protocolsdk.Metadata{
		ID:             "fire-smoke-mqtt",
		Name:           "智慧烟感 MQTT 协议包",
		Version:        "1.0.0",
		Description:    "消防光电感烟/感温复合探测器标准 MQTT JSON 上报协议包",
		Transport:      "MQTT",
		PayloadFormat:  "json",
		DeviceCategory: "smoke_detector",
		Properties: []protocolsdk.PropertyDef{
			{Code: "smoke_ppm", Name: "烟雾浓度", Type: "number", Unit: "ppm", Min: ptr(0), Max: ptr(2000)},
			{Code: "temperature", Name: "环境温度", Type: "number", Unit: "℃", Min: ptr(-40), Max: ptr(150)},
			{Code: "battery_pct", Name: "电池电量", Type: "number", Unit: "%", Min: ptr(0), Max: ptr(100)},
			{Code: "fault_code", Name: "故障码", Type: "string", Description: "设备自检故障码"},
		},
		FaultCodes: map[string]string{
			"E01": "烟室污染或灰尘堆积，建议清理防尘网并排查现场施工扬尘",
			"E02": "电池欠压，建议尽快更换电池",
			"E03": "光电传感器硬件故障，建议现场检修更换",
		},
	}
}

func (smokeDetectorProtocol) Decode(raw []byte, ctx protocolsdk.Context) (protocolsdk.Message, error) {
	var payload struct {
		DeviceID    string  `json:"deviceId"`
		SmokePPM    float64 `json:"smoke_ppm"`
		Temperature float64 `json:"temperature"`
		BatteryPct  float64 `json:"battery_pct"`
		Alarm       bool    `json:"alarm"`
		FaultCode   string  `json:"fault_code"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return protocolsdk.Message{}, fmt.Errorf("invalid json payload: %w", err)
	}
	props := map[string]any{
		"smoke_ppm":   payload.SmokePPM,
		"temperature": payload.Temperature,
		"battery_pct": payload.BatteryPct,
	}
	if payload.FaultCode != "" {
		props["fault_code"] = payload.FaultCode
	}
	msg := protocolsdk.Message{
		DeviceID:    payload.DeviceID,
		MessageType: "PROPERTY_REPORT",
		Properties:  props,
	}
	if payload.Alarm || payload.SmokePPM >= 300 {
		msg.MessageType = "ALARM_REPORT"
		msg.Alarm = map[string]any{
			"alarmType": "SMOKE_DETECTED",
			"level":     "HIGH",
			"content":   fmt.Sprintf("烟雾浓度 %.1f ppm，温度 %.1f ℃", payload.SmokePPM, payload.Temperature),
		}
	}
	return msg, nil
}

func (smokeDetectorProtocol) Samples() []protocolsdk.Sample {
	return []protocolsdk.Sample{
		{
			Name:               "正常心跳遥测",
			Payload:            map[string]any{"smoke_ppm": 12.5, "temperature": 24.3, "battery_pct": 96},
			ExpectedType:       "PROPERTY_REPORT",
			ExpectedProperties: map[string]any{"smoke_ppm": 12.5, "temperature": 24.3, "battery_pct": 96.0},
		},
		{
			Name:               "高浓度烟雾告警",
			Payload:            map[string]any{"smoke_ppm": 450, "temperature": 62.0, "battery_pct": 95, "alarm": true},
			ExpectedType:       "ALARM_REPORT",
			ExpectedProperties: map[string]any{"smoke_ppm": 450.0, "temperature": 62.0},
		},
	}
}

func main() {
	protocolsdk.Serve(smokeDetectorProtocol{})
}
