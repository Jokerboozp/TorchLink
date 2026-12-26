export const alarmTypes = {
  FIRE_RISK: '火灾风险',
  FIRE: '火灾告警',
  SMOKE_DETECTED: '检测到烟雾',
  FLAME_DETECTED: '检测到火焰',
  HIGH_TEMPERATURE: '温度过高',
  DEVICE_FAULT: '设备故障',
  DEVICE_OFFLINE: '设备离线',
  WATER_PRESSURE_LOW: '水压过低',
  WATER_LEVEL_ABNORMAL: '水位异常',
  ELECTRICAL_FIRE: '电气火灾',
  GAS_LEAK: '可燃气体泄漏',
  MANUAL_ALARM: '手动报警',
  DEVICE_HEALTH: '设备健康'
}
export const alarmLevels = { CRITICAL: '紧急', HIGH: '高', MEDIUM: '中', LOW: '低', INFO: '提示' }
// 设备健康巡检结论等级，与巡检 PDF 文档的中文一致。
export const inspectionSeverities = { INFO: '正常', LOW: '低风险', MEDIUM: '关注', HIGH: '高风险', CRITICAL: '严重' }
export const alarmStatuses = { ACTIVE: '活动中', ACKED: '已确认', RECOVERED: '已恢复', CLOSED: '已关闭', SUPPRESSED: '已抑制' }
export const alarmSources = {
  device: '设备上报',
  'managed-device': '受管设备',
  mqtt: 'MQTT 接入',
  http: 'HTTP 接入',
  manual: '人工录入',
  system: '系统检测',
  'device-signal': '健康信号'
}
export const enabledStatuses = { ENABLED: '已启用', DISABLED: '已停用', DRAFT: '草稿', PUBLISHED: '已发布' }
export const deviceRoles = { DIRECT: '独立设备', GATEWAY: '主设备', CHILD: '子设备' }
export const businessStatuses = {
  ONLINE: '在线',
  ALARM: '告警中',
  OFFLINE: '离线',
  SUSPECTED_OFFLINE: '疑似离线',
  NEVER_SEEN: '尚未上报',
  UNKNOWN: '未知'
}
export const connectionStatuses = { CONNECTED: '已连接', DISCONNECTED: '未连接', UNKNOWN: '未知' }
export const stateSources = {
  RAW_MESSAGE: '设备上报',
  ACTIVE_ALARM: '活动告警',
  LISTENER_SESSION: '网络会话',
  RAW_MESSAGE_TIMEOUT: '上报超时'
}
export const dataStatuses = { ACTIVE: '数据活跃', SILENT: '数据静默', UNKNOWN: '未知' }
export const categories = {
  smoke_detector: '烟感探测器',
  electrical_fire: '电气火灾探测器',
  smoke: '烟雾探测器',
  fire: '火灾探测器',
  water_pressure: '水压传感器',
  gateway: '边缘网关',
  sensor: '通用传感器',
  other: '其他设备'
}
export const parsers = {
  iot_standard_parser: '平台标准协议',
  go_protocol_parser: 'Go 协议包'
}
export const messageTypes = {
  PROPERTY_REPORT: { label: '属性上报', description: '设备测点、开关量和当前状态值' },
  EVENT_REPORT: { label: '事件上报', description: '一次性发生的事件，例如复位、心跳或测试' },
  ALARM_REPORT: {
    label: '告警上报',
    description: '设备明确上报的告警事件；无需告警规则即可生成平台告警，规则可额外提供分类、等级或联动动作'
  },
  STATE_CHANGE: { label: '状态变化', description: '设备在线、离线或业务状态发生变化' },
  COMMAND_REPLY: { label: '指令应答', description: '设备对平台下发指令的响应' },
  LOG_REPORT: { label: '日志上报', description: '设备运行日志或诊断信息' }
}
export const messageTypeLabel = value => messageTypes[String(value ?? '')]?.label || '其他消息'
export const label = (map, value, fallback = '未知') => map[String(value ?? '')] || fallback
export const alarmLevel = value =>
  label(
    alarmLevels,
    String(value ?? '')
      .trim()
      .toUpperCase(),
    '未设置'
  )
export const alarmType = value => label(alarmTypes, value, '其他告警类型')
export function tagType(value) {
  value = String(value ?? '')
    .trim()
    .toUpperCase()
  if (['ONLINE', 'ENABLED', 'PUBLISHED', 'RECOVERED'].includes(value)) return 'success'
  if (['ACTIVE', 'MEDIUM', 'ACKED'].includes(value)) return 'warning'
  if (['ALARM', 'HIGH', 'CRITICAL'].includes(value)) return 'danger'
  if (['CLOSED', 'SUPPRESSED'].includes(value)) return 'neutral'
  return 'info'
}

export const commandStatuses = {
  QUEUED: '已排队，等待节点领取',
  DISPATCHING: '已领取，正在发送或等待应答',
  SENT: '已发送，执行结果未确认',
  ACKNOWLEDGED: '已收到协议应答',
  SUCCEEDED: '执行成功',
  FAILED: '执行失败',
  REJECTED: '执行前已拒绝',
  EXPIRED: '领取前已过期',
  UNKNOWN: '执行结果未知，不自动重发'
}

// 状态圆点的色调：只用于展示，存储与接口仍使用原始状态代码。
export const businessStatusTones = {
  ONLINE: 'success',
  ALARM: 'danger',
  SUSPECTED_OFFLINE: 'warning',
  OFFLINE: 'neutral',
  NEVER_SEEN: 'neutral',
  UNKNOWN: 'neutral'
}
export const alarmStatusTones = {
  ACTIVE: 'danger',
  ACKED: 'warning',
  RECOVERED: 'success',
  CLOSED: 'neutral',
  SUPPRESSED: 'neutral'
}
export const enabledStatusTones = { ENABLED: 'success', PUBLISHED: 'success', DISABLED: 'warning', DRAFT: 'info' }
export const tone = (map, value) =>
  map[
    String(value ?? '')
      .trim()
      .toUpperCase()
  ] || 'neutral'
export const ruleActionPages = {
  alarms: '告警中心',
  floorplan: '平面监控',
  dashboard: '运行总览',
  devices: '设备管理',
  inspection: '智能巡检',
  raw: '原始报文',
  rules: '告警规则',
  ai: '智能助手',
  knowledge: '知识库',
  products: '设备模板',
  protocols: '协议开发',
  integration: '模拟设备测试'
}
const formatActionMinutes = value => {
  const mins = Number(value) || 30
  return mins >= 60 && mins % 60 === 0 ? `${mins / 60}小时` : `${mins}分钟`
}
export function formatRuleAction(action) {
  if (!action) return '—'
  if (typeof action === 'string') {
    const code = action.trim().toUpperCase()
    const names = {
      OPEN_PAGE: '打开平台页面',
      DISABLE_DEVICE: '停用设备',
      MAINTENANCE_SILENCE: '设备检修静默',
      LOCATE_FLOORPLAN: '平面图定位高亮',
      QUERY_DEVICE: '查询特定设备',
      TRIGGER_AI_DIAGNOSIS: 'AI 告警归因',
      CAPTURE_CAMERA_SNAPSHOT: '自动抓拍摄像头留证',
      SNAPSHOT_EVIDENCE: '留存复盘证据包',
      DOWNLOAD_LOGS: '下载时段日志',
      OPEN_RAW_WINDOW: '查看时段报文'
    }
    return names[code] || action
  }
  const type = String(action.type || '').trim().toUpperCase()
  const deviceLabel = action.deviceId ? action.deviceId : '触发设备'
  if (type === 'OPEN_PAGE') {
    const pageName = ruleActionPages[action.page] || action.page
    return pageName ? `打开页面 · ${pageName}` : '打开平台页面'
  }
  if (type === 'DISABLE_DEVICE') return `停用设备 · ${deviceLabel}`
  if (type === 'MAINTENANCE_SILENCE') return `检修静默 · ${deviceLabel}（${formatActionMinutes(action.durationMinutes || 60)}）`
  if (type === 'LOCATE_FLOORPLAN') return `平面定位 · ${deviceLabel}`
  if (type === 'QUERY_DEVICE') return `查询设备 · ${deviceLabel}`
  if (type === 'TRIGGER_AI_DIAGNOSIS') return '自动 AI 告警归因'
  if (type === 'CAPTURE_CAMERA_SNAPSHOT') return '自动抓拍关联摄像头留证'
  if (type === 'SNAPSHOT_EVIDENCE') return `留存证据包 · ${deviceLabel}（近${formatActionMinutes(action.windowMinutes || 30)}）`
  if (type === 'DOWNLOAD_LOGS') return `下载日志 · ${deviceLabel}（近${formatActionMinutes(action.windowMinutes || 30)}）`
  if (type === 'OPEN_RAW_WINDOW') return `查看报文 · ${deviceLabel}（近${formatActionMinutes(action.windowMinutes || 30)}）`
  return type || '未知联动'
}
export const dispositionResults = { REAL_FIRE: '真实火警', FALSE_ALARM: '误报', TEST: '测试', MAINTENANCE: '检修', FAULT: '设备故障' }
export const rootCauseCategories = {
  CONSTRUCTION_DUST: '施工扬尘/油烟干扰',
  SENSOR_POLLUTION: '传感器污染/积灰',
  PIPE_MICRO_LEAK: '管网微漏/稳压异常',
  POWER_FAULT: '供电/电池/线路故障',
  EQUIPMENT_AGING: '设备老化/硬件故障',
  REAL_FIRE: '真实火情/险情',
  OTHER: '其他原因'
}
export const isCritical = value =>
  String(value ?? '')
    .trim()
    .toUpperCase() === 'CRITICAL'
export const cameraAccessLabel = value => {
  const code = String(value ?? '').trim()
  return code.toLowerCase() === 'gb28181' ? 'GB/T 28181' : code.toUpperCase()
}
// 与服务端 Alarm.RequiresVerification 一致：紧急告警和火灾类告警关闭前须填写核实结论。
const fireTypes = new Set(['FIRE', 'FIRE_RISK', 'SMOKE_DETECTED', 'FLAME_DETECTED', 'ELECTRICAL_FIRE', 'MANUAL_ALARM', 'GAS_LEAK'])
export const requiresVerification = alarm => isCritical(alarm?.alarmLevel) || fireTypes.has(String(alarm?.alarmType || '').toUpperCase())
