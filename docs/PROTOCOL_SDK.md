# 协议包 SDK 开发与打包指南

FirePulse 采用类 JetLinks 的**预编译 Go 协议包**作为唯一设备接入扩展机制：开发者引用零依赖的 `pkg/protocolsdk` 实现协议解码逻辑，本地用 `cmd/proto-pack` 测试并交叉编译打包成 `.zip`，上传到平台即自动完成 SHA256 校验、内置样例测试、常驻 Worker 模式探测与物模型继承。

---

## 1. 接口契约（`pkg/protocolsdk`）

核心必需接口 `protocolsdk.Protocol`：

```go
type Protocol interface {
    Meta() Metadata
    Decode(raw []byte, ctx Context) (Message, error)
    Samples() []Sample
}
```

可选扩展接口：
- `IngressHandler`：`Ingress(buf []byte, ctx Context) (Frame, error)` — 用于 TCP/UDP 拆帧、心跳应答与设备标识提取。
- `CommandEncoder`：`Encode(cmd Command, ctx Context) (Frame, error)` — 用于下行指令编码。
- `OperationSampler`：`OperationSamples() []OperationSample` — 为 `ingress`/`encode` 提供上传期自动验证样例。

### 自描述元数据驱动 AI 与物模型
`Meta()` 返回的 `Metadata` 包含：
- `DeviceCategory`：消防设备品类（如 `smoke_detector`、`water_pressure`、`electrical_fire`），产品绑定时自动继承。
- `Properties`：物模型属性定义（编码、名称、类型、单位、量程 `Min/Max`），自动写入产品物模型并驱动 `sensor_stuck` 巡检。
- `FaultCodes`：厂家故障码词典（如 `"E01": "烟室污染"`），自动写入产品元数据并被云端 AI 告警归因插件 `protocol_fault_codes` 直接引用。

---

## 2. 本地测试与打包（`cmd/proto-pack`）

仓库内置 5 个完整参考协议包：
- `examples/protocols/gb26875-tcp`：国标 GB/T 26875.3 消防用户信息传输装置 TCP 协议包（粘包分帧、0x03 自动 ACK、按消防部件地址解析火警与故障）
- `examples/protocols/fire-modbus-tcp`：消防水电通用 Modbus TCP 协议包（MBAP 分帧、水压/液位/剩余电流/线温寄存器解析与消音/复位/轮询编码）
- `examples/protocols/smoke-mqtt`：光电烟感 MQTT JSON 协议包
- `examples/protocols/water-pressure-tcp`：消防水压 TCP HEX + Ingress 拆帧协议包
- `examples/protocols/electrical-fire-http`：电气火灾 HTTP JSON + 下行指令编码协议包

GB/T 26875 和消防 Modbus TCP 示例从 1.0.1 起通过 `event.components` 按部件上报告警及恢复。升级时上传并发布新包，在模拟测试中逐行输入同一 TCP 连接的 HEX 报警帧和正常帧，核对部件标识和状态变化。只读预览不会写入业务告警。再切换产品绑定，旧版设备级活动告警需人工核实处置，不能按新部件标识自动关闭。

一键打包默认使用当前架构，可设置 `TARGET_OS=linux TARGET_ARCH=amd64`。多架构参数 `TARGET_PLATFORMS=linux/amd64,linux/arm64` 优先。

```bash
# 运行内置示例协议包单元测试（含 GB/T 26875 与消防 Modbus TCP 分帧/解码/编码断言）
go test -count=1 ./examples/protocols/...

# 一键打包示例协议包
bash scripts/build-example-protocols.sh ./dist/protocols
```

也可单独打包指定目录：

```bash
go run ./cmd/proto-pack \
  -dir ./examples/protocols/smoke-mqtt \
  -out ./fire-smoke-mqtt-1.0.0.zip \
  -platforms linux/amd64
```

打包产物 `.zip` 包含：
- `manifest.json`（协议元数据、物模型、故障码、内置样例、各架构入口路径与 SHA256 校验和）
- `bin/<os>_<arch>/protocol`（`CGO_ENABLED=0` 静态编译二进制，支持 `describe`、单次执行和带 `requestId` 的常驻 `serve` 流模式）

---

## 3. 3 步极简接入闭环

1. **上传协议包**：进入前端「协议开发」点击「上传协议包 (.zip)」，或调用 `POST /api/v2/protocols/packages`（表单字段 `package` + `publish=true`）。平台校验 `manifest.json`、二进制 SHA256、跑通全部内置样例并自动开启常驻 Worker 池。
2. **模板绑定协议包**：进入「设备模板」新建/编辑模板，从已发布协议包列表中选择（含内置标准 JSON 协议 `iot-standard@1.0.0`），系统自动继承品类、物模型与故障码词典；TCP/UDP 协议可直接在模板上启用内置端口监听（`listener.port` / `network` / `idleTimeoutSec`）。支持一键版本升级与回滚（`POST /api/v2/products/:id/protocol-binding/rollback`）。
3. **设备登记上线**：在「设备管理」登记设备并绑定到单位/建筑/楼层点位，即可开始数据上报、原文归档、规则告警与云端 AI 归因/巡检。
