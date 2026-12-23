// 消防水电通用 Modbus TCP 协议包（适配水压变送器、水箱液位计与电气火灾监控主机）。
//
// 打包命令：
//
//	go run ./cmd/proto-pack -dir ./examples/protocols/fire-modbus-tcp -out ./fire-modbus-tcp.zip
package main

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"

	"iot-platform/pkg/protocolsdk"
)

// Modbus TCP MBAP + PDU 帧结构（功能码 0x03 / 0x04 读寄存器应答）：
//
//	[0..1] Transaction ID (uint16 BE)
//	[2..3] Protocol ID = 0x0000
//	[4..5] Length = remaining bytes from UnitID (uint16 BE)
//	[6]    Unit ID (站号 -> modbus-unit-<id>)
//	[7]    Function Code (0x03 保持寄存器 / 0x04 输入寄存器)
//	[8]    Byte Count (10 bytes = 5 个 16 位寄存器)
//	[9..10]  Reg0: 管网水压 (uint16 BE, 0.1 kPa)
//	[11..12] Reg1: 水箱液位 (uint16 BE, 0.01 m)
//	[13..14] Reg2: 剩余电流 (uint16 BE, mA)
//	[15..16] Reg3: 线缆温度 (int16 BE, 0.1 ℃)
//	[17..18] Reg4: 状态掩码 (bit0=欠压, bit1=低液位, bit2=漏电告警, bit3=超温告警, bit4=传感器故障)
type fireModbusTCP struct{}

func ptr(v float64) *float64 { return &v }

func (fireModbusTCP) Meta() protocolsdk.Metadata {
	return protocolsdk.Metadata{
		ID:             "fire-modbus-tcp",
		Name:           "消防水电通用 Modbus TCP 协议包",
		Version:        "1.0.1",
		Description:    "支持标准 Modbus TCP MBAP 分帧、消防水压/液位/剩余电流/线温寄存器解析及消音/复位/轮询下行指令编码。",
		Transport:      "TCP",
		PayloadFormat:  "hex",
		DeviceCategory: "water_pressure",
		Properties: []protocolsdk.PropertyDef{
			{Code: "pressure_kpa", Name: "管网水压", Type: "number", Unit: "kPa", Min: ptr(0), Max: ptr(2500)},
			{Code: "water_level", Name: "水箱液位", Type: "number", Unit: "m", Min: ptr(0), Max: ptr(20)},
			{Code: "residual_current", Name: "剩余电流", Type: "number", Unit: "mA", Min: ptr(0), Max: ptr(2000)},
			{Code: "temperature", Name: "线缆温度", Type: "number", Unit: "℃", Min: ptr(-20), Max: ptr(200)},
			{Code: "fault_code", Name: "故障码", Type: "string"},
		},
		FaultCodes: map[string]string{
			"MB_PRESSURE_LOW": "消防管网欠压，请核查稳压泵与干管阀门",
			"MB_WATER_LOW":    "消防水箱液位过低，请核查补水阀与液位计",
			"MB_LEAKAGE":      "电气回路剩余电流超限，存在漏电火灾风险",
			"MB_OVERTEMP":     "线缆温度超限，请核查过载或端子虚接",
			"MB_SENSOR_FAULT": "现场变送器或探头采集异常，请检查供电与接线",
		},
	}
}

func (fireModbusTCP) Ingress(buf []byte, _ protocolsdk.Context) (protocolsdk.Frame, error) {
	if len(buf) < 7 {
		return protocolsdk.Frame{NeedMore: true}, nil
	}
	if binary.BigEndian.Uint16(buf[2:4]) != 0 {
		return protocolsdk.Frame{}, errors.New("modbus-tcp: non-zero MBAP protocol identifier")
	}
	length := int(binary.BigEndian.Uint16(buf[4:6]))
	if length < 2 || length > 260 {
		return protocolsdk.Frame{}, fmt.Errorf("modbus-tcp: invalid MBAP length %d", length)
	}
	totalLen := 6 + length
	if len(buf) < totalLen {
		return protocolsdk.Frame{NeedMore: true}, nil
	}
	tx := binary.BigEndian.Uint16(buf[0:2])
	unitID := buf[6]
	fn := buf[7]
	return protocolsdk.Frame{
		Consumed:      totalLen,
		DeviceID:      fmt.Sprintf("modbus-unit-%d", unitID),
		CorrelationID: fmt.Sprintf("%d:%d:%02x", tx, unitID, fn),
	}, nil
}

func (fireModbusTCP) Decode(raw []byte, ctx protocolsdk.Context) (protocolsdk.Message, error) {
	if len(raw) < 9 || binary.BigEndian.Uint16(raw[2:4]) != 0 {
		return protocolsdk.Message{}, errors.New("modbus-tcp: invalid MBAP frame")
	}
	unitID := raw[6]
	fn := raw[7]
	if fn == 0x06 {
		if len(raw) < 12 {
			return protocolsdk.Message{}, errors.New("modbus-tcp: truncated 0x06 write reply")
		}
		devID := ctx.DeviceID
		if devID == "" {
			devID = fmt.Sprintf("modbus-unit-%d", unitID)
		}
		return protocolsdk.Message{
			DeviceID:    devID,
			MessageType: "COMMAND_REPLY",
			Properties: map[string]any{
				"unit_id":          int(unitID),
				"register_address": int(binary.BigEndian.Uint16(raw[8:10])),
				"register_value":   int(binary.BigEndian.Uint16(raw[10:12])),
			},
		}, nil
	}
	if fn != 0x03 && fn != 0x04 {
		return protocolsdk.Message{}, fmt.Errorf("modbus-tcp: unsupported function code 0x%02x", fn)
	}
	byteCount := int(raw[8])
	if byteCount < 10 || len(raw) < 9+byteCount {
		return protocolsdk.Message{}, errors.New("modbus-tcp: expected at least 5 registers (10 bytes)")
	}
	regs := raw[9 : 9+byteCount]
	pressure := float64(binary.BigEndian.Uint16(regs[0:2])) / 10.0
	waterLevel := float64(binary.BigEndian.Uint16(regs[2:4])) / 100.0
	residual := float64(binary.BigEndian.Uint16(regs[4:6]))
	temp := float64(int16(binary.BigEndian.Uint16(regs[6:8]))) / 10.0
	statusMask := binary.BigEndian.Uint16(regs[8:10])

	devID := ctx.DeviceID
	if devID == "" {
		devID = fmt.Sprintf("modbus-unit-%d", unitID)
	}
	props := map[string]any{
		"unit_id":          int(unitID),
		"pressure_kpa":     pressure,
		"water_level":      waterLevel,
		"residual_current": residual,
		"temperature":      temp,
		"status_mask":      int(statusMask),
	}
	msg := protocolsdk.Message{
		DeviceID:    devID,
		MessageType: "STATE_CHANGE",
		Event: map[string]any{"components": []any{
			map[string]any{"id": "pressure", "name": "消防管网欠压", "alarms": map[string]bool{"WATER_PRESSURE_LOW": statusMask&1 != 0}},
			map[string]any{"id": "level", "name": "消防水箱低液位", "alarms": map[string]bool{"WATER_PRESSURE_LOW": statusMask&2 != 0}},
			map[string]any{"id": "leakage", "name": "电气漏电", "alarms": map[string]bool{"ELECTRICAL_FIRE": statusMask&4 != 0}},
			map[string]any{"id": "temperature", "name": "线缆超温", "alarms": map[string]bool{"ELECTRICAL_FIRE": statusMask&8 != 0}},
			map[string]any{"id": "sensor", "name": "传感器故障", "alarms": map[string]bool{"DEVICE_FAULT": statusMask&16 != 0}},
		}},
		Properties: props,
	}
	switch {
	case (statusMask & 0x0004) != 0:
		props["fault_code"] = "MB_LEAKAGE"
		msg.MessageType = "ALARM_REPORT"
		msg.Alarm = map[string]any{
			"alarmType": "ELECTRICAL_FIRE",
			"level":     "CRITICAL",
			"content":   fmt.Sprintf("Modbus 终端 %s 剩余电流超限：%.0f mA", devID, residual),
		}
	case (statusMask & 0x0008) != 0:
		props["fault_code"] = "MB_OVERTEMP"
		msg.MessageType = "ALARM_REPORT"
		msg.Alarm = map[string]any{
			"alarmType": "ELECTRICAL_FIRE",
			"level":     "HIGH",
			"content":   fmt.Sprintf("Modbus 终端 %s 线缆超温：%.1f ℃", devID, temp),
		}
	case (statusMask & 0x0001) != 0:
		props["fault_code"] = "MB_PRESSURE_LOW"
		msg.MessageType = "ALARM_REPORT"
		msg.Alarm = map[string]any{
			"alarmType": "WATER_PRESSURE_LOW",
			"level":     "HIGH",
			"content":   fmt.Sprintf("Modbus 终端 %s 消防水压过低：%.1f kPa", devID, pressure),
		}
	case (statusMask & 0x0002) != 0:
		props["fault_code"] = "MB_WATER_LOW"
		msg.MessageType = "ALARM_REPORT"
		msg.Alarm = map[string]any{
			"alarmType": "WATER_PRESSURE_LOW",
			"level":     "MEDIUM",
			"content":   fmt.Sprintf("Modbus 终端 %s 消防水箱低液位：%.2f m", devID, waterLevel),
		}
	case (statusMask & 0x0010) != 0:
		props["fault_code"] = "MB_SENSOR_FAULT"
		msg.MessageType = "ALARM_REPORT"
		msg.Alarm = map[string]any{
			"alarmType": "DEVICE_FAULT",
			"level":     "MEDIUM",
			"content":   fmt.Sprintf("Modbus 终端 %s 传感器采集故障", devID),
		}
	}
	return msg, nil
}

func (fireModbusTCP) Encode(cmd protocolsdk.Command, _ protocolsdk.Context) (protocolsdk.Frame, error) {
	action := cmd.Name
	if action == "" && cmd.Params != nil {
		action, _ = cmd.Params["action"].(string)
	}
	unit := byte(1)
	if cmd.Params != nil {
		if u, ok := cmd.Params["unitId"].(float64); ok && u >= 1 && u <= 247 {
			unit = byte(u)
		}
	}
	frame := make([]byte, 12)
	binary.BigEndian.PutUint16(frame[0:2], 1)
	binary.BigEndian.PutUint16(frame[2:4], 0)
	binary.BigEndian.PutUint16(frame[4:6], 6)
	frame[6] = unit
	switch action {
	case "poll", "read":
		frame[7] = 0x03
		binary.BigEndian.PutUint16(frame[8:10], 0)
		binary.BigEndian.PutUint16(frame[10:12], 5)
	case "mute":
		frame[7] = 0x06
		binary.BigEndian.PutUint16(frame[8:10], 100)
		binary.BigEndian.PutUint16(frame[10:12], 1)
	case "reset":
		frame[7] = 0x06
		binary.BigEndian.PutUint16(frame[8:10], 101)
		binary.BigEndian.PutUint16(frame[10:12], 1)
	default:
		return protocolsdk.Frame{}, fmt.Errorf("modbus-tcp: unsupported command %q (use poll/mute/reset)", action)
	}
	return protocolsdk.Frame{Reply: frame, CorrelationID: fmt.Sprintf("%d:%d:%02x", 1, unit, frame[7])}, nil
}

func makeSampleModbusFrame(tx uint16, unit byte, pressureDeciKPa, levelCm, residualMA uint16, tempDeciC int16, mask uint16) string {
	frame := make([]byte, 19)
	binary.BigEndian.PutUint16(frame[0:2], tx)
	binary.BigEndian.PutUint16(frame[2:4], 0)
	binary.BigEndian.PutUint16(frame[4:6], 13)
	frame[6] = unit
	frame[7] = 0x03
	frame[8] = 10
	binary.BigEndian.PutUint16(frame[9:11], pressureDeciKPa)
	binary.BigEndian.PutUint16(frame[11:13], levelCm)
	binary.BigEndian.PutUint16(frame[13:15], residualMA)
	binary.BigEndian.PutUint16(frame[15:17], uint16(tempDeciC))
	binary.BigEndian.PutUint16(frame[17:19], mask)
	return hex.EncodeToString(frame)
}

func (fireModbusTCP) Samples() []protocolsdk.Sample {
	normalHex := makeSampleModbusFrame(1, 1, 3500, 285, 45, 365, 0)
	lowPressureHex := makeSampleModbusFrame(2, 1, 1100, 240, 48, 370, 0x0001)
	leakageHex := makeSampleModbusFrame(3, 2, 3400, 280, 620, 680, 0x0004)
	return []protocolsdk.Sample{
		{
			Name:          "正常水电遥测读数",
			DeviceID:      "modbus-unit-1",
			PayloadFormat: "hex",
			Payload:       normalHex,
			ExpectedType:  "STATE_CHANGE",
			ExpectedProperties: map[string]any{
				"pressure_kpa":     350.0,
				"water_level":      2.85,
				"residual_current": 45.0,
				"temperature":      36.5,
			},
		},
		{
			Name:          "消防管网欠压告警",
			DeviceID:      "modbus-unit-1",
			PayloadFormat: "hex",
			Payload:       lowPressureHex,
			ExpectedType:  "ALARM_REPORT",
			ExpectedProperties: map[string]any{
				"pressure_kpa": 110.0,
				"fault_code":   "MB_PRESSURE_LOW",
			},
		},
		{
			Name:          "电气火灾漏电告警",
			DeviceID:      "modbus-unit-2",
			PayloadFormat: "hex",
			Payload:       leakageHex,
			ExpectedType:  "ALARM_REPORT",
			ExpectedProperties: map[string]any{
				"residual_current": 620.0,
				"fault_code":       "MB_LEAKAGE",
			},
		},
	}
}

func (fireModbusTCP) OperationSamples() []protocolsdk.OperationSample {
	normalHex := makeSampleModbusFrame(1, 1, 3500, 285, 45, 365, 0)
	return []protocolsdk.OperationSample{
		{
			Name:            "Modbus TCP MBAP 分帧识别",
			Operation:       "ingress",
			Data:            normalHex,
			ExpectedDevice:  "modbus-unit-1",
			ExpectedConsume: len(normalHex) / 2,
		},
		{
			Name:          "下行消音指令编码",
			Operation:     "encode",
			Command:       map[string]any{"action": "mute", "unitId": 1},
			ExpectedReply: "000100000006010600640001",
		},
	}
}

func main() {
	protocolsdk.Serve(fireModbusTCP{})
}
