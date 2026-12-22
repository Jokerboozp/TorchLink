// 电气火灾监控探测器（HTTP JSON + 下行控制编码）示例协议包。
//
// 打包命令：
//
//	go run ./cmd/proto-pack -src ./examples/protocols/electrical-fire-http -out ./electrical-fire-http.zip
package main

import (
	"encoding/json"
	"fmt"

	"iot-platform/pkg/protocolsdk"
)

type electricalFireProtocol struct{}

func ptr(v float64) *float64 { return &v }

func (electricalFireProtocol) Meta() protocolsdk.Metadata {
	return protocolsdk.Metadata{
		ID:             "electrical-fire-http",
		Name:           "电气火灾探测器标准 HTTP 协议",
		Version:        "1.0.0",
		Description:    "支持剩余电流、线缆温度、相电压上报与消音/自检下行指令编码。",
		Transport:      "HTTP",
		PayloadFormat:  "json",
		DeviceCategory: "electrical_fire",
		Properties: []protocolsdk.PropertyDef{
			{Code: "residual_current", Name: "剩余电流", Type: "number", Unit: "mA", Min: ptr(0), Max: ptr(2000)},
			{Code: "temperature", Name: "线缆温度", Type: "number", Unit: "℃", Min: ptr(-20), Max: ptr(200)},
			{Code: "voltage", Name: "相电压", Type: "number", Unit: "V", Min: ptr(0), Max: ptr(500)},
		},
		FaultCodes: map[string]string{
			"E101": "剩余电流互感器断线或短路",
			"E102": "线缆温度传感器故障",
			"E201": "剩余电流超限预警（疑似线路老化漏电）",
			"E202": "线缆温度超限告警（疑似过载或接头虚接）",
		},
	}
}

func (electricalFireProtocol) Decode(raw []byte, _ protocolsdk.Context) (protocolsdk.Message, error) {
	var body struct {
		DeviceID        string  `json:"deviceId"`
		ResidualCurrent float64 `json:"residualCurrent"`
		Temperature     float64 `json:"temperature"`
		Voltage         float64 `json:"voltage"`
		FaultCode       string  `json:"faultCode"`
		Alarm           bool    `json:"alarm"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return protocolsdk.Message{}, fmt.Errorf("invalid electrical-fire json: %w", err)
	}
	props := map[string]any{
		"residual_current": body.ResidualCurrent,
		"temperature":      body.Temperature,
		"voltage":          body.Voltage,
	}
	if body.FaultCode != "" {
		props["fault_code"] = body.FaultCode
	}
	msg := protocolsdk.Message{
		DeviceID:    body.DeviceID,
		MessageType: "PROPERTY_REPORT",
		Properties:  props,
	}
	if body.Alarm || body.ResidualCurrent >= 500 || body.Temperature >= 85 {
		msg.MessageType = "ALARM_REPORT"
		msg.Alarm = map[string]any{
			"alarmType": "ELECTRICAL_FIRE",
			"level":     "CRITICAL",
			"content":   fmt.Sprintf("电气火灾告警：剩余电流 %.1fmA，线缆温度 %.1f℃", body.ResidualCurrent, body.Temperature),
		}
	}
	return msg, nil
}

func (electricalFireProtocol) Encode(cmd protocolsdk.Command, _ protocolsdk.Context) (protocolsdk.Frame, error) {
	action := cmd.Name
	if action == "" && cmd.Params != nil {
		action, _ = cmd.Params["action"].(string)
	}
	if action == "" {
		return protocolsdk.Frame{}, fmt.Errorf("command action is required")
	}
	payload, err := json.Marshal(map[string]any{
		"deviceId": cmd.DeviceID,
		"cmd":      action,
	})
	if err != nil {
		return protocolsdk.Frame{}, err
	}
	return protocolsdk.Frame{
		Reply:         payload,
		CorrelationID: cmd.DeviceID + ":" + action,
	}, nil
}

func (electricalFireProtocol) Samples() []protocolsdk.Sample {
	return []protocolsdk.Sample{
		{
			Name:          "正常周期上报",
			DeviceID:      "ef-001",
			PayloadFormat: "json",
			Payload: map[string]any{
				"deviceId":        "ef-001",
				"residualCurrent": 45.5,
				"temperature":     38.2,
				"voltage":         221.0,
			},
			ExpectedType: "PROPERTY_REPORT",
			ExpectedProperties: map[string]any{
				"residual_current": 45.5,
				"temperature":      38.2,
			},
		},
		{
			Name:          "剩余电流超限告警",
			DeviceID:      "ef-001",
			PayloadFormat: "json",
			Payload: map[string]any{
				"deviceId":        "ef-001",
				"residualCurrent": 620.0,
				"temperature":     72.0,
				"voltage":         218.5,
				"faultCode":       "E201",
				"alarm":           true,
			},
			ExpectedType: "ALARM_REPORT",
			ExpectedProperties: map[string]any{
				"residual_current": 620.0,
				"fault_code":       "E201",
			},
		},
	}
}

func (electricalFireProtocol) OperationSamples() []protocolsdk.OperationSample {
	return []protocolsdk.OperationSample{
		{
			Name:      "下行消音指令编码",
			Operation: "encode",
			Command:   map[string]any{"action": "mute"},
		},
	}
}

func main() {
	protocolsdk.Serve(electricalFireProtocol{})
}
