<script setup>
import { can } from '../permissions'
import { takeNavigation } from '../router/paths'
// 页面统一接收父级导航事件，避免多根节点透传监听器警告。
defineEmits(['navigate'])
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { UiMessage, UiMessageBox } from '../ui/feedback.js'
import { api, isAbort, notifyError } from '../api'
import { useListLoader } from '../composables/useListLoader'
import { confirmDelete } from '../deleteAction'
import { alarmLevels, alarmType, alarmTypes, formatRuleAction, label, tagType } from '../labels'
import { Plus, RefreshCw, Search, Wand2 } from '@lucide/vue'
import DataTableCard from '../components/layout/DataTableCard.vue'
import FilterBar from '../components/layout/FilterBar.vue'
import RowActions from '../components/layout/RowActions.vue'
import StatusDot from '../components/layout/StatusDot.vue'
import DeviceFilterSelect from '../components/DeviceFilterSelect.vue'
import ProductFilterSelect from '../components/ProductFilterSelect.vue'
import { errorMessage } from '../presentation'
import { usePageState } from '../composables/usePageState.js'
import { confirmClose, trackDialogForm } from '../composables/unsavedGuard.js'
import { usePagedList } from '../composables/usePagedList'

const rules = ref([])
const dialog = ref(false)
const draftDialog = ref(false)
const loading = ref(false)
const prompt = ref('')
const draft = ref(null)
const drafting = ref(false)
const draftError = ref('')
const page = ref(1)
const pageSize = ref(10)
const total = ref(0)
const keyword = ref('')
const statusFilter = ref('')
const togglingRules = reactive(new Set())
const filteredRules = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  const st = statusFilter.value
  if (!q && !st) return rules.value
  return rules.value.filter(row => {
    if (st === 'enabled' && !row.enabled) return false
    if (st === 'disabled' && row.enabled) return false
    if (!q) return true
    return [row.name, row.id, row.description, alarmType(row.alarmType)].some(v =>
      String(v || '')
        .toLowerCase()
        .includes(q)
    )
  })
})
// 页码与每页条数在刷新或切换菜单后恢复。
usePageState('rules', { page, pageSize })
const blank = () => ({
  id: '',
  name: '',
  description: '',
  alarmType: 'FIRE_RISK',
  level: 'HIGH',
  productId: '',
  match: 'all',
  expression: '',
  durationSeconds: 0,
  cooldownSeconds: 0,
  activeStart: '',
  activeEnd: '',
  enabled: true
})
const form = reactive(blank())
const conditionOperators = [
  { label: '大于 (>)', value: '>' },
  { label: '大于等于 (>=)', value: '>=' },
  { label: '小于 (<)', value: '<' },
  { label: '小于等于 (<=)', value: '<=' },
  { label: '等于 (==)', value: '==' },
  { label: '不等于 (!=)', value: '!=' },
  { label: '包含 (contains)', value: 'contains' },
  { label: '字段存在 (exists)', value: 'exists' }
]
const actionTypes = [
  { label: '[现场] 平面图定位高亮', value: 'LOCATE_FLOORPLAN', hint: '自动跳转平面监控并高亮目标设备所在楼层与点位' },
  { label: '[现场] 设备进入检修静默', value: 'MAINTENANCE_SILENCE', hint: '服务端将目标设备设为检修静默，抑制重复告警风暴且保留数据采集' },
  { label: '[现场] 停用设备', value: 'DISABLE_DEVICE', hint: '服务端自动停用目标设备并级联置为离线，快速止损' },
  { label: '[现场] 查询特定设备', value: 'QUERY_DEVICE', hint: '自动打开目标设备（如关联水泵/网关）详情排查实时状态' },
  { label: '[现场] 自动触发 AI 告警归因', value: 'TRIGGER_AI_DIAGNOSIS', hint: '服务端自动启动云端 AI 根因分析并生成现场排查建议（无人值守生效）' },
  { label: '[现场] 自动抓拍关联摄像头留证', value: 'CAPTURE_CAMERA_SNAPSHOT', hint: '服务端自动抓拍告警关联摄像头的现场画面，写入告警附件留证（需启用视频模块）' },
  { label: '[复盘] 自动留存复盘证据包', value: 'SNAPSHOT_EVIDENCE', hint: '服务端自动抓取告警时段原始报文与遥测快照，固化为告警附件永久留存' },
  { label: '[复盘] 下载时段日志到本地', value: 'DOWNLOAD_LOGS', hint: '值班在线时自动打包下载告警前指定时段的原始报文 ZIP 到本地' },
  { label: '[复盘] 查看告警时段原始报文', value: 'OPEN_RAW_WINDOW', hint: '自动跳转原始报文并预填设备与告警时段，便于查看解析与回放' },
  { label: '[页面] 打开业务页面', value: 'OPEN_PAGE', hint: '自动跳转到指定平台页面并附带告警/设备上下文' }
]
const logWindowOptions = [
  { label: '告警前 5 分钟', value: 5 },
  { label: '告警前 15 分钟', value: 15 },
  { label: '告警前 30 分钟', value: 30 },
  { label: '告警前 1 小时', value: 60 },
  { label: '告警前 3 小时', value: 180 },
  { label: '告警前 24 小时', value: 1440 }
]
const silenceDurationOptions = [
  { label: '静默 15 分钟', value: 15 },
  { label: '静默 30 分钟', value: 30 },
  { label: '静默 1 小时', value: 60 },
  { label: '静默 2 小时', value: 120 },
  { label: '静默 4 小时', value: 240 },
  { label: '静默 24 小时', value: 1440 }
]
const actionPages = [
  { label: '告警中心', value: 'alarms' },
  { label: '平面监控', value: 'floorplan' },
  { label: '设备管理', value: 'devices' },
  { label: '智能巡检', value: 'inspection' },
  { label: '原始报文', value: 'raw' }
]
const supportedVisualActionTypes = new Set(actionTypes.map(item => item.value))
const actionHint = type => actionTypes.find(item => item.value === type)?.hint || ''
const actionNeedsDevice = type =>
  ['LOCATE_FLOORPLAN', 'MAINTENANCE_SILENCE', 'DISABLE_DEVICE', 'QUERY_DEVICE', 'SNAPSHOT_EVIDENCE', 'DOWNLOAD_LOGS', 'OPEN_RAW_WINDOW'].includes(
    type
  )
const actionNeedsWindow = type => ['SNAPSHOT_EVIDENCE', 'DOWNLOAD_LOGS', 'OPEN_RAW_WINDOW'].includes(type)
const fireRulePresets = [
  {
    key: 'smoke_fire',
    label: '光电烟感火灾告警',
    data: {
      name: '光电烟感火灾告警',
      description: '感烟探测器触发烟雾报警或浓度超限，恢复正常后自动消警',
      alarmType: 'SMOKE_DETECTED',
      level: 'CRITICAL',
      match: 'any',
      conditions: [
        { field: 'smoke', operator: '==', value: true },
        { field: 'smoke_density', operator: '>', value: 0.5 }
      ],
      recovery: [{ field: 'smoke', operator: '==', value: false }],
      actions: [{ type: 'OPEN_PAGE', page: 'alarms' }],
      durationSeconds: 0,
      cooldownSeconds: 60
    }
  },
  {
    key: 'water_pressure_low',
    label: '消防管网欠压预警',
    data: {
      name: '消防管网欠压预警',
      description: '消火栓/喷淋管网压力低于 150 kPa 持续 30 秒触发，压力恢复至 200 kPa 自动恢复',
      alarmType: 'WATER_PRESSURE_LOW',
      level: 'HIGH',
      match: 'all',
      conditions: [{ field: 'pressure_kpa', operator: '<', value: 150 }],
      recovery: [{ field: 'pressure_kpa', operator: '>=', value: 200 }],
      actions: [{ type: 'OPEN_PAGE', page: 'alarms' }],
      durationSeconds: 30,
      cooldownSeconds: 300
    }
  },
  {
    key: 'water_tank_low',
    label: '消防水箱低液位告警',
    data: {
      name: '消防水箱低液位告警',
      description: '屋顶消防水箱液位低于 1.5m 持续 60 秒触发预警',
      alarmType: 'WATER_PRESSURE_LOW',
      level: 'MEDIUM',
      match: 'all',
      conditions: [{ field: 'water_level', operator: '<', value: 1.5 }],
      recovery: [{ field: 'water_level', operator: '>=', value: 1.8 }],
      actions: [],
      durationSeconds: 60,
      cooldownSeconds: 300
    }
  },
  {
    key: 'electrical_leakage',
    label: '电气火灾剩余电流超限',
    data: {
      name: '电气火灾剩余电流超限',
      description: '配电回路剩余电流达到 500mA 立即触发高危电气火灾告警',
      alarmType: 'ELECTRICAL_FIRE',
      level: 'CRITICAL',
      match: 'all',
      conditions: [{ field: 'residual_current', operator: '>=', value: 500 }],
      recovery: [{ field: 'residual_current', operator: '<', value: 300 }],
      actions: [{ type: 'OPEN_PAGE', page: 'alarms' }],
      durationSeconds: 0,
      cooldownSeconds: 120
    }
  },
  {
    key: 'cable_overtemp',
    label: '电气火灾线缆超温告警',
    data: {
      name: '电气火灾线缆超温告警',
      description: '线缆温度超过 85℃ 持续 15 秒触发高危告警，降至 60℃ 以下自动恢复',
      alarmType: 'ELECTRICAL_FIRE',
      level: 'HIGH',
      match: 'all',
      conditions: [{ field: 'temperature', operator: '>=', value: 85 }],
      recovery: [{ field: 'temperature', operator: '<', value: 60 }],
      actions: [],
      durationSeconds: 15,
      cooldownSeconds: 180
    }
  },
  {
    key: 'gas_leak',
    label: '可燃气体泄漏告警',
    data: {
      name: '可燃气体泄漏告警',
      description: '可燃气体浓度达到 25 ppm 触发严重告警，低于 10 ppm 自动恢复',
      alarmType: 'GAS_LEAK',
      level: 'CRITICAL',
      match: 'all',
      conditions: [{ field: 'gas_ppm', operator: '>=', value: 25 }],
      recovery: [{ field: 'gas_ppm', operator: '<', value: 10 }],
      actions: [{ type: 'OPEN_PAGE', page: 'alarms' }],
      durationSeconds: 0,
      cooldownSeconds: 60
    }
  }
]
const selectedPreset = ref('')
const visualConditions = ref([])
const visualRecovery = ref([])
const visualActions = ref([])

function parseScalar(raw) {
  const s = String(raw ?? '').trim()
  if (s === 'true') return true
  if (s === 'false') return false
  if (s !== '' && !Number.isNaN(Number(s))) return Number(s)
  return s
}

function normalizeVisualAction(a = {}) {
  const type = String(a.type || 'LOCATE_FLOORPLAN').trim().toUpperCase()
  return {
    type: supportedVisualActionTypes.has(type) ? type : 'OPEN_PAGE',
    page: a.page || 'alarms',
    deviceId: a.deviceId || '',
    windowMinutes: Number(a.windowMinutes) || 30,
    durationMinutes: Number(a.durationMinutes) || 60
  }
}

function serializeCondition(c, defaultOp) {
  return {
    field: String(c.field).trim(),
    operator: c.operator || defaultOp,
    value: c.operator === 'exists' ? true : parseScalar(c.value)
  }
}

function serializeVisualAction(a) {
  const type = String(a?.type || '').trim().toUpperCase()
  if (type === 'OPEN_PAGE') return a.page ? { type: 'OPEN_PAGE', page: a.page } : null
  if (type === 'TRIGGER_AI_DIAGNOSIS' || type === 'CAPTURE_CAMERA_SNAPSHOT') return { type }
  const deviceId = String(a.deviceId || '').trim()
  if (type === 'DISABLE_DEVICE' || type === 'QUERY_DEVICE' || type === 'LOCATE_FLOORPLAN') {
    return deviceId ? { type, deviceId } : { type }
  }
  if (type === 'MAINTENANCE_SILENCE') {
    const durationMinutes = Math.min(10080, Math.max(1, Number(a.durationMinutes) || 60))
    return deviceId ? { type, deviceId, durationMinutes } : { type, durationMinutes }
  }
  if (type === 'SNAPSHOT_EVIDENCE' || type === 'DOWNLOAD_LOGS' || type === 'OPEN_RAW_WINDOW') {
    const windowMinutes = Math.min(10080, Math.max(1, Number(a.windowMinutes) || 30))
    return deviceId ? { type, deviceId, windowMinutes } : { type, windowMinutes }
  }
  return null
}

function addVisualAction() {
  if (visualActions.value.length >= 4) return UiMessage.warning('每条规则最多配置 4 个联动动作')
  visualActions.value.push(normalizeVisualAction({ type: 'LOCATE_FLOORPLAN' }))
}

const advancedSummary = computed(() => {
  const parts = []
  const recCount = visualRecovery.value.filter(c => String(c.field || '').trim()).length
  if (recCount > 0) parts.push(`${recCount} 条恢复条件`)
  if (Number(form.durationSeconds) > 0) parts.push(`持续 ${form.durationSeconds}s`)
  if (Number(form.cooldownSeconds) > 0) parts.push(`冷却 ${form.cooldownSeconds}s`)
  if (form.activeStart || form.activeEnd) parts.push(`${form.activeStart || '00:00'}–${form.activeEnd || '24:00'}`)
  return parts.length ? parts.join(' · ') : '默认立即触发、全天生效'
})

function applyFirePreset(key) {
  const preset = fireRulePresets.find(item => item.key === key)
  if (!preset) return
  const d = preset.data
  Object.assign(form, {
    name: d.name,
    description: d.description,
    alarmType: d.alarmType,
    level: d.level,
    match: d.match,
    expression: '',
    durationSeconds: d.durationSeconds,
    cooldownSeconds: d.cooldownSeconds,
    enabled: false
  })
  visualConditions.value = (d.conditions || []).map(c => ({ field: c.field || '', operator: c.operator || '>', value: c.value ?? '' }))
  visualRecovery.value = (d.recovery || []).map(c => ({ field: c.field || '', operator: c.operator || '<', value: c.value ?? '' }))
  visualActions.value = (d.actions || []).map(normalizeVisualAction)
  selectedPreset.value = ''
  UiMessage.success(`已填入预设“${preset.label}”（默认草稿，可按现场阈值调整后保存）`)
}

// 编辑弹窗关闭前检查未保存的修改；只读查看不会产生修改。
const formGuard = trackDialogForm(dialog, () => ({
  ...form,
  visualConditions: visualConditions.value,
  visualRecovery: visualRecovery.value,
  visualActions: visualActions.value
}))
async function closeEditor() {
  if (await confirmClose(formGuard.dirty())) dialog.value = false
}
const fieldKinds = { property: '属性', event: '事件', eventField: '事件字段' }
const productFields = ref([])
const fieldPick = ref('')
const fieldsLoader = useListLoader()
watch(
  () => [dialog.value, form.productId],
  async ([visible, productId]) => {
    productFields.value = []
    fieldPick.value = ''
    if (!visible || !productId) return fieldsLoader.cancel()
    try {
      const result = await fieldsLoader.run(signal => api(`/api/v1/rules/fields?productId=${encodeURIComponent(productId)}`, { signal }))
      productFields.value = result.items || []
    } catch (error) {
      if (!isAbort(error)) productFields.value = []
    }
  }
)
function fieldLabel(item) {
  const extra = [
    item.unit,
    item.alarmHigh != null ? `高阈值 ${item.alarmHigh}` : '',
    item.alarmLow != null ? `低阈值 ${item.alarmLow}` : ''
  ]
    .filter(Boolean)
    .join(' · ')
  return `${item.name || item.field}（${fieldKinds[item.kind] || item.kind} ${item.field}${extra ? ` · ${extra}` : ''}）`
}
function insertField(key) {
  const item = productFields.value.find(x => `${x.kind}:${x.field}` === key)
  fieldPick.value = ''
  if (!item) return
  const field = item.kind === 'property' ? item.field : `event.${item.field}`
  const numeric = ['number', 'integer'].includes(item.dataType)
  const condition =
    item.kind === 'event'
      ? { field, operator: 'exists', value: '' }
      : numeric && item.alarmLow != null && item.alarmHigh == null
        ? { field, operator: '<', value: item.alarmLow }
        : numeric
          ? { field, operator: '>', value: item.alarmHigh ?? item.max ?? 0 }
          : item.dataType === 'boolean'
            ? { field, operator: '==', value: true }
            : { field, operator: '==', value: '' }
  visualConditions.value.push(condition)
}

const loader = useListLoader(loading)
const loadError = ref('')
async function load() {
  try {
    // 规则表单的产品下拉按关键字远程检索，列表不预先加载全部设备模板。
    const rulesData = await loader.run(signal => api(`/api/v1/rules?page=${page.value}&pageSize=${pageSize.value}`, { signal }))
    rules.value = rulesData.items || []
    total.value = Number(rulesData.total ?? rules.value.length)
    loadError.value = ''
  } catch (error) {
    if (!isAbort(error)) loadError.value = error?.status === 401 ? '' : errorMessage(error) || '告警规则读取失败'
  }
}

const { changePage, changePageSize } = usePagedList(() => load(), { page, pageSize })

function open(value) {
  for (const key of Object.keys(form)) delete form[key]
  Object.assign(
    form,
    blank(),
    value
      ? {
          id: value.id || '',
          name: value.name || '',
          description: value.description || '',
          alarmType: value.alarmType || 'FIRE_RISK',
          level: value.level || 'HIGH',
          productId: value.productId || '',
          match: value.match || 'all',
          expression: value.expression || '',
          durationSeconds: Number(value.durationSeconds) || 0,
          cooldownSeconds: Number(value.cooldownSeconds) || 0,
          activeStart: value.activeStart || '',
          activeEnd: value.activeEnd || '',
          enabled: value.enabled ?? true
        }
      : {}
  )
  const rawCond = Array.isArray(value?.conditions) && value.conditions.length
    ? value.conditions
    : value?.expression
      ? []
      : [{ field: 'temperature', operator: '>', value: 80 }]
  visualConditions.value = rawCond.map(c => ({ field: c.field || '', operator: c.operator || '>', value: c.value ?? '' }))
  visualRecovery.value = Array.isArray(value?.recovery)
    ? value.recovery.map(c => ({ field: c.field || '', operator: c.operator || '<', value: c.value ?? '' }))
    : []
  visualActions.value = Array.isArray(value?.actions) ? value.actions.map(normalizeVisualAction) : []
  trialDevice.value = ''
  trial.value = null
  dialog.value = true
}

const trialDevice = ref('')
const trial = ref(null)
const trying = ref(false)
const saving = ref(false)
watch(
  [form, visualConditions, visualRecovery, trialDevice],
  () => {
    trial.value = null
  },
  { deep: true }
)
async function submitWithConflictConfirm(path, method, payload, confirmButtonText = '忽略冲突并保存') {
  try {
    await api(path, { method, body: payload })
    return true
  } catch (err) {
    if (err?.status === 409 && err?.details?.type === 'rule-conflict') {
      const list = Array.isArray(err.details.conflicts) ? err.details.conflicts : []
      const summary = list.length
        ? list
            .map(item =>
              typeof item === 'string'
                ? item
                : [item.ruleName || item.name || item.ruleId || item.id, item.reason || item.detail || item.message]
                    .filter(Boolean)
                    .join('：')
            )
            .join('；')
        : err.originalMessage || '与现有规则存在重叠或冲突'
      try {
        await UiMessageBox.confirm(`检测到规则冲突：${summary}。是否仍要继续操作？`, '规则冲突确认', {
          type: 'warning',
          confirmButtonText,
          cancelButtonText: '返回修改'
        })
      } catch {
        return false
      }
      await api(`${path}?confirmConflicts=true`, { method, body: payload })
      return true
    }
    throw err
  }
}

async function save(preview = false) {
  if (saving.value || trying.value) return
  if (preview === true) trying.value = true
  else saving.value = true
  try {
    const conditions = visualConditions.value.filter(c => String(c.field || '').trim()).map(c => serializeCondition(c, '>'))
    const recovery = visualRecovery.value.filter(c => String(c.field || '').trim()).map(c => serializeCondition(c, '<'))
    const actions = visualActions.value.map(serializeVisualAction).filter(Boolean)
    const value = {
      ...form,
      expression: String(form.expression || '').trim(),
      activeStart: String(form.activeStart || '').trim(),
      activeEnd: String(form.activeEnd || '').trim(),
      conditions,
      recovery,
      actions,
      durationSeconds: Number(form.durationSeconds) || 0,
      cooldownSeconds: Number(form.cooldownSeconds) || 0
    }
    if (!value.expression && !value.conditions.length) throw new Error('请至少填写一条触发条件')
    if (preview === true) {
      const body = JSON.stringify({ rule: value, deviceId: trialDevice.value })
      const result = await api('/api/v1/rules/preview', { method: 'POST', body })
      if (dialog.value && trialDevice.value === JSON.parse(body).deviceId) trial.value = result
      return
    }
    const id = value.id
    delete value.id
    const path = id ? `/api/v1/rules/${encodeURIComponent(id)}` : '/api/v1/rules'
    const method = id ? 'PUT' : 'POST'
    const saved = await submitWithConflictConfirm(path, method, JSON.stringify(value), '忽略冲突并保存')
    if (!saved) return
    UiMessage.success('规则已保存')
    dialog.value = false
    await load()
  } catch (error) {
    notifyError(error)
  } finally {
    trying.value = false
    saving.value = false
  }
}

function remove(id) {
  const rule = rules.value.find(item => item.id === id)
  return confirmDelete({
    label: rule?.name || id,
    path: `/api/v1/rules/${encodeURIComponent(id)}`,
    warning: '删除后规则将不再参与告警计算，历史告警仍会保留。',
    onDeleted: load
  })
}

async function toggleRuleEnabled(row, nextEnabled) {
  if (!can('PUT /api/v1/rules/:id') || togglingRules.has(row.id)) return
  const previous = row.enabled
  togglingRules.add(row.id)
  row.enabled = nextEnabled
  try {
    const payload = { ...row, enabled: nextEnabled }
    delete payload.id
    delete payload.genginePlaceholder
    const confirmed = await submitWithConflictConfirm(
      `/api/v1/rules/${encodeURIComponent(row.id)}`,
      'PUT',
      JSON.stringify(payload),
      nextEnabled ? '忽略冲突并启用' : '忽略冲突并保存'
    )
    if (!confirmed) {
      row.enabled = previous
      return
    }
    UiMessage.success(nextEnabled ? '规则已启用' : '规则已停用')
  } catch (error) {
    row.enabled = previous
    notifyError(error)
  } finally {
    togglingRules.delete(row.id)
  }
}

const draftExamples = [
  { label: '高温烟雾火警', text: '烟感设备温度超过 80 度且检测到烟雾时，立即触发紧急火灾告警，温度降到 60 度以下自动恢复。' },
  { label: '消防管网欠压', text: '消防管网压力低于 150 kPa 持续 30 秒触发高等级欠压告警，恢复到 200 kPa 以上自动消警。' },
  { label: '电气剩余电流超限', text: '配电箱剩余电流达到 500 mA 立即触发紧急电气火灾告警。' },
  { label: '设备低电量预警', text: '无线传感器电池电量低于 20% 时触发低等级设备故障预警。' }
]
const promptLength = computed(() => prompt.value.trim().length)

function openDraft() {
  draftError.value = ''
  draftDialog.value = true
}

function fillDraftExample(text) {
  prompt.value = text
  draftError.value = ''
}

async function createDraft() {
  const text = prompt.value.trim()
  if (text.length < 6) {
    draftError.value = '请至少输入 6 个字的告警需求，需包含监测指标、触发阈值和告警等级（可点击上方示例快速填充）。'
    return
  }
  if (text.length > 500) {
    draftError.value = '规则描述不超过 500 字，请精简后重试。'
    return
  }
  drafting.value = true
  draftError.value = ''
  draft.value = null
  try {
    const data = await api('/api/v1/ai/rule-draft', { method: 'POST', body: JSON.stringify({ text }) })
    draft.value = data.draft
  } catch (e) {
    draftError.value = errorMessage(e) || '未能从当前描述中提取有效触发条件，请明确监测指标、阈值和告警等级后重试。'
  } finally {
    drafting.value = false
  }
}

function useDraft() {
  open({ ...draft.value, id: '', enabled: false })
  draftDialog.value = false
}

function conditionText(item) {
  if (item.expression) return item.expression
  if (Array.isArray(item.conditions) && item.conditions.length)
    return `${item.conditions.length} 个条件 · ${item.match === 'any' ? '任一满足' : '全部满足'}`
  return '未配置条件'
}

function actionText(item) {
  if (!Array.isArray(item.actions) || !item.actions.length) return '无联动动作'
  return item.actions.map(action => formatRuleAction(action)).join('、')
}

onMounted(async () => {
  await load()
  const detail = takeNavigation()
  if (detail.ruleDraft) open({ ...detail.ruleDraft, ...(detail.persisted ? {} : { id: '' }), enabled: false })
})
function rowActions(row) {
  return [
    { key: 'edit', label: '编辑', permission: 'PUT /api/v1/rules/:id', onClick: () => open(row) },
    { key: 'delete', label: '删除', type: 'danger', permission: 'DELETE /api/v1/rules/:id', onClick: () => remove(row.id) }
  ]
}
</script>

<template>
  <FilterBar>
    <ui-input
      v-model="keyword"
      class="rules-search"
      clearable
      maxlength="128"
      placeholder="搜索规则名称/编号"
      aria-label="搜索告警规则"
    >
      <template #prefix><Search /></template>
    </ui-input>
    <ui-select v-model="statusFilter" class="rules-status-select" clearable placeholder="全部状态" aria-label="按启用状态筛选">
      <ui-option value="enabled" label="已启用" />
      <ui-option value="disabled" label="已停用" />
    </ui-select>
    <template #actions>
      <ui-button :loading="loading" @click="load"><RefreshCw />刷新</ui-button>
      <ui-button v-if="can('menu:ai')" v-permission="'POST /api/v1/ai/rule-draft'" @click="openDraft"><Wand2 />智能生成规则草稿</ui-button>
      <ui-button v-permission="'POST /api/v1/rules'" type="primary" @click="open()"><Plus />手动添加规则</ui-button>
    </template>
  </FilterBar>

  <DataTableCard
    :title="`告警规则 · ${total} 条`"
    :error="loadError"
    @retry="load()"
    :page="page"
    :page-size="pageSize"
    :total="total"
    @update:page="changePage"
    @update:page-size="changePageSize"
  >
    <ui-table v-loading="loading" :data="filteredRules">
      <ui-table-column label="规则" min-width="190">
        <template #default="{ row }"
          ><b>{{ row.name }}</b
          ><small class="subline">{{ row.id }}</small></template
        >
      </ui-table-column>
      <ui-table-column label="告警类型" min-width="112"
        ><template #default="{ row }">{{ alarmType(row.alarmType) }}</template></ui-table-column
      >
      <ui-table-column label="等级" width="84" align="center"
        ><template #default="{ row }"
          ><ui-tag
            :type="tagType(row.level)"
            :class="{ 'tag-critical': String(row.level || '').toUpperCase() === 'CRITICAL' }"
            round
            >{{ label(alarmLevels, row.level, '未设置') }}</ui-tag
          ></template
        ></ui-table-column
      >
      <ui-table-column label="状态" width="120"
        ><template #default="{ row }"
          ><ui-switch
            v-if="can('PUT /api/v1/rules/:id')"
            :model-value="Boolean(row.enabled)"
            :disabled="togglingRules.has(row.id)"
            :active-text="row.enabled ? '已启用' : ''"
            :inactive-text="row.enabled ? '' : '已停用'"
            @update:model-value="val => toggleRuleEnabled(row, val)"
          />
          <StatusDot v-else :tone="row.enabled ? 'success' : 'info'" :label="row.enabled ? '已启用' : '草稿'" /></template
      ></ui-table-column>
      <ui-table-column label="触发条件" min-width="160" show-overflow-tooltip
        ><template #default="{ row }">{{ conditionText(row) }}</template></ui-table-column
      >
      <ui-table-column label="联动动作" min-width="175" show-overflow-tooltip
        ><template #default="{ row }">{{ actionText(row) }}</template></ui-table-column
      >
      <ui-table-column label="操作" width="180" fixed="right" align="right"
        ><template #default="{ row }"><RowActions :actions="rowActions(row)" /></template
      ></ui-table-column>
      <template #empty><ui-empty :description="keyword.trim() || statusFilter ? '没有符合筛选条件的告警规则' : '暂无规则，可手动添加或使用智能生成草稿'" /></template>
    </ui-table>
  </DataTableCard>

  <ui-dialog v-model="draftDialog" title="智能规则草稿" width="min(640px, 94vw)">
    <div class="draft-guide">
      <p class="draft-guide__tip">
        请描述<strong>监测指标 + 触发阈值/条件 + 告警等级</strong>（6–500 字），可选补充持续时长或恢复条件。
      </p>
      <div class="draft-examples">
        <span class="draft-examples__label">示例：</span>
        <button
          v-for="item in draftExamples"
          :key="item.label"
          type="button"
          class="draft-example-chip"
          @click="fillDraftExample(item.text)"
        >
          {{ item.label }}
        </button>
      </div>
    </div>
    <ui-input
      v-model="prompt"
      type="textarea"
      :rows="4"
      maxlength="500"
      placeholder="例如：烟感设备温度超过 80 度且检测到烟雾时，触发紧急火灾告警。"
    />
    <div class="draft-input-foot">
      <small :class="{ 'is-short': promptLength > 0 && promptLength < 6 }">
        {{ promptLength < 6 ? `还需输入至少 ${6 - promptLength} 字` : `已输入 ${promptLength} / 500 字` }}
      </small>
      <ui-button
        v-permission="'POST /api/v1/ai/rule-draft'"
        type="primary"
        :loading="drafting"
        :disabled="promptLength < 6 || promptLength > 500"
        @click="createDraft"
        >生成草稿</ui-button
      >
    </div>
    <ui-alert
      v-if="draftError"
      class="top-gap"
      type="warning"
      :closable="false"
      show-icon
      title="请补充更明确的规则描述"
      :description="draftError"
    />
    <ui-card v-if="draft" shadow="never" class="inner-card top-gap">
      <ui-descriptions :column="1">
        <ui-descriptions-item label="规则名称">{{ draft.name || '未命名' }}</ui-descriptions-item>
        <ui-descriptions-item label="规则说明">{{ draft.description || '未填写，可在编辑页补充' }}</ui-descriptions-item>
        <ui-descriptions-item label="告警类型">{{ alarmType(draft.alarmType) }}</ui-descriptions-item>
        <ui-descriptions-item label="告警等级">{{ label(alarmLevels, draft.level, '未设置') }}</ui-descriptions-item>
        <ui-descriptions-item label="触发条件">{{ conditionText(draft) }}</ui-descriptions-item>
        <ui-descriptions-item label="联动动作">{{ actionText(draft) }}</ui-descriptions-item>
        <ui-descriptions-item label="启用状态">待人工确认（默认草稿）</ui-descriptions-item>
      </ui-descriptions>
      <ui-button class="top-gap" type="primary" @click="useDraft">载入可视化编辑器</ui-button>
    </ui-card>
    <template #footer><ui-button @click="draftDialog = false">关闭</ui-button></template>
  </ui-dialog>

  <ui-dialog
    :model-value="dialog"
    :title="form.id ? `编辑规则 · ${form.name}` : '手动添加规则'"
    width="min(740px, 94vw)"
    destroy-on-close
    @update:model-value="value => value || closeEditor()"
  >
    <ui-form :model="form" label-position="top" class="rule-editor-form">
      <div v-if="!form.id" class="rule-preset-bar">
        <span class="rule-preset-bar__label">快速预设</span>
        <ui-select
          v-model="selectedPreset"
          clearable
          size="small"
          class="rule-preset-bar__select"
          placeholder="可选：按常见消防场景一键填充"
          @update:model-value="applyFirePreset"
        >
          <ui-option v-for="item in fireRulePresets" :key="item.key" :label="item.label" :value="item.key" />
        </ui-select>
      </div>

      <section class="rule-editor-section">
        <div class="rule-basic-top">
          <ui-form-item label="规则名称" class="rule-basic-name">
            <ui-input v-model="form.name" placeholder="例如：配电箱过温自动断电告警" />
          </ui-form-item>
          <ui-form-item label="启用状态" class="rule-basic-switch">
            <ui-switch v-model="form.enabled" active-text="立即启用" inactive-text="草稿" />
          </ui-form-item>
        </div>
        <div class="rule-grid-3">
          <ui-form-item label="告警类型">
            <ui-select v-model="form.alarmType">
              <ui-option v-for="(text, key) in alarmTypes" :key="key" :label="text" :value="key" />
            </ui-select>
          </ui-form-item>
          <ui-form-item label="告警等级">
            <ui-select v-model="form.level">
              <ui-option v-for="(text, key) in alarmLevels" :key="key" :label="text" :value="key" />
            </ui-select>
          </ui-form-item>
          <ui-form-item label="所属模板（可选）">
            <ProductFilterSelect v-model="form.productId" class="ui-select" :custom="false" placeholder="全部模板" aria-label="所属模板" />
          </ui-form-item>
        </div>
        <ui-form-item label="规则说明（可选）">
          <ui-input v-model="form.description" placeholder="简要说明触发场景与处置目的" />
        </ui-form-item>
      </section>

      <section class="rule-editor-section">
        <div class="rule-editor-heading">
          <h3>触发条件</h3>
          <div class="rule-heading-controls">
            <span class="rule-match-label">条件关系</span>
            <ui-select v-model="form.match" size="small" class="rule-match-select" aria-label="条件关系">
              <ui-option label="全部满足" value="all" />
              <ui-option label="任一满足" value="any" />
            </ui-select>
          </div>
        </div>

        <ui-form-item v-if="productFields.length" label="从模板物模型快速填入">
          <ui-select v-model="fieldPick" filterable placeholder="选择属性或事件，追加一条触发条件" @update:model-value="insertField">
            <ui-option
              v-for="item in productFields"
              :key="`${item.kind}:${item.field}`"
              :label="fieldLabel(item)"
              :value="`${item.kind}:${item.field}`"
            />
          </ui-select>
        </ui-form-item>

        <div class="visual-cond-list">
          <div v-for="(row, idx) in visualConditions" :key="idx" class="visual-cond-row">
            <ui-input v-model="row.field" placeholder="字段名，如 temperature / smoke" />
            <ui-select v-model="row.operator">
              <ui-option v-for="op in conditionOperators" :key="op.value" :label="op.label" :value="op.value" />
            </ui-select>
            <ui-input v-if="row.operator !== 'exists'" v-model="row.value" placeholder="阈值，如 80 / true" />
            <span v-else class="visual-cond-placeholder">无需阈值</span>
            <ui-button size="small" plain type="danger" @click="visualConditions.splice(idx, 1)">删除</ui-button>
          </div>
          <div class="visual-cond-actions">
            <ui-button size="small" @click="visualConditions.push({ field: '', operator: '>', value: '' })">+ 添加条件</ui-button>
          </div>
        </div>
      </section>

      <section class="rule-editor-section">
        <div class="rule-editor-heading">
          <h3>命中后联动动作（可选）</h3>
          <ui-button v-if="visualActions.length < 4" size="small" @click="addVisualAction">+ 添加联动</ui-button>
        </div>
        <div v-if="!visualActions.length" class="rule-empty-inline">
          未配置联动动作。可组合添加现场管控（平面定位、检修静默、停用设备、查询关联设备、自动 AI 归因）与复盘取证（自动留存证据包、下载日志、查看时段报文）。
        </div>
        <div v-else class="visual-action-list">
          <div v-for="(act, idx) in visualActions" :key="idx" class="visual-action-item">
            <div class="visual-action-row">
              <ui-select v-model="act.type" class="visual-action-type" aria-label="联动动作类型">
                <ui-option v-for="t in actionTypes" :key="t.value" :label="t.label" :value="t.value" />
              </ui-select>

              <ui-select v-if="act.type === 'OPEN_PAGE'" v-model="act.page" class="visual-action-target" aria-label="目标页面">
                <ui-option v-for="p in actionPages" :key="p.value" :label="`打开${p.label}`" :value="p.value" />
              </ui-select>

              <DeviceFilterSelect
                v-if="actionNeedsDevice(act.type)"
                v-model="act.deviceId"
                class="visual-action-target"
                placeholder="留空为当前触发设备，可指定设备"
              />

              <ui-select
                v-if="act.type === 'MAINTENANCE_SILENCE'"
                v-model="act.durationMinutes"
                class="visual-action-window"
                aria-label="静默时长"
              >
                <ui-option v-for="opt in silenceDurationOptions" :key="opt.value" :label="opt.label" :value="opt.value" />
              </ui-select>

              <ui-select
                v-if="actionNeedsWindow(act.type)"
                v-model="act.windowMinutes"
                class="visual-action-window"
                aria-label="日志采集时段"
              >
                <ui-option v-for="opt in logWindowOptions" :key="opt.value" :label="opt.label" :value="opt.value" />
              </ui-select>

              <ui-button size="small" plain type="danger" class="visual-action-remove" @click="visualActions.splice(idx, 1)"
                >删除</ui-button
              >
            </div>
            <small class="visual-action-hint">{{ actionHint(act.type) }}</small>
          </div>
        </div>
      </section>

      <details class="rule-advanced-panel">
        <summary>
          <span>高级选项</span>
          <small>{{ advancedSummary }}</small>
        </summary>
        <div class="rule-advanced-body">
          <ui-form-item label="自动恢复条件（满足后自动消警）">
            <div class="visual-cond-list">
              <div v-for="(row, idx) in visualRecovery" :key="idx" class="visual-cond-row">
                <ui-input v-model="row.field" placeholder="字段名，如 temperature" />
                <ui-select v-model="row.operator">
                  <ui-option v-for="op in conditionOperators" :key="op.value" :label="op.label" :value="op.value" />
                </ui-select>
                <ui-input v-if="row.operator !== 'exists'" v-model="row.value" placeholder="恢复阈值，如 60" />
                <span v-else class="visual-cond-placeholder">无需阈值</span>
                <ui-button size="small" plain type="danger" @click="visualRecovery.splice(idx, 1)">删除</ui-button>
              </div>
              <div class="visual-cond-actions">
                <ui-button size="small" @click="visualRecovery.push({ field: '', operator: '<', value: '' })">+ 添加恢复条件</ui-button>
              </div>
            </div>
          </ui-form-item>

          <div class="form-grid">
            <ui-form-item label="持续防抖（秒）"><ui-input-number v-model="form.durationSeconds" :min="0" /></ui-form-item>
            <ui-form-item label="冷却周期（秒）"><ui-input-number v-model="form.cooldownSeconds" :min="0" :max="604800" /></ui-form-item>
            <ui-form-item label="生效开始时间">
              <ui-time-picker v-model="form.activeStart" clearable placeholder="留空全天" aria-label="生效开始时间" />
            </ui-form-item>
            <ui-form-item label="生效结束时间">
              <ui-time-picker v-model="form.activeEnd" clearable placeholder="如 06:00" aria-label="生效结束时间" />
            </ui-form-item>
          </div>

          <div v-if="can('POST /api/v1/rules/preview') && can('menu:devices')" class="rule-trial-box">
            <div class="rule-trial-row">
              <DeviceFilterSelect v-model="trialDevice" placeholder="选择设备试算最近 50 条历史消息" />
              <ui-button :disabled="!trialDevice || saving" :loading="trying" @click="save(true)">历史条件试算</ui-button>
            </div>
            <p v-if="trial" class="rule-trial-result">
              命中 {{ trial.matches }} / {{ trial.total }} 条。{{
                trial.last ? '最近命中 ' + new Date(trial.last).toLocaleString() + ' · ' + (trial.fields?.join('、') || '表达式成立') : ''
              }}
            </p>
          </div>
        </div>
      </details>
    </ui-form>
    <template #footer
      ><ui-button @click="closeEditor">取消</ui-button
      ><ui-button v-permission="['POST /api/v1/rules', 'PUT /api/v1/rules/:id']" type="primary" @click="save">保存规则</ui-button></template
    >
  </ui-dialog>
</template>

<style scoped>
.draft-guide {
  margin-bottom: 10px;
}
.draft-guide__tip {
  margin: 0 0 8px;
  color: var(--text-secondary);
  font-size: 13px;
  line-height: 1.5;
}
.draft-examples {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.draft-examples__label {
  color: var(--text-muted);
  font-size: 12px;
}
.draft-example-chip {
  padding: 3px 10px;
  border: 1px solid var(--border-strong);
  border-radius: 999px;
  background: var(--surface-inset);
  color: var(--text-secondary);
  font-size: 12px;
  cursor: pointer;
  transition:
    border-color 0.15s ease,
    color 0.15s ease,
    background-color 0.15s ease;
}
.draft-example-chip:hover {
  border-color: var(--primary);
  background: var(--primary-soft);
  color: var(--primary-text);
}
.draft-input-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-top: 10px;
}
.draft-input-foot small {
  color: var(--text-muted);
  font-size: 12px;
}
.draft-input-foot small.is-short {
  color: var(--warning-text);
}
.rule-preset-bar {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 12px;
  margin-bottom: 10px;
  border: 1px dashed var(--border);
  border-radius: 8px;
  background: var(--surface-inset);
}
.rule-preset-bar__label {
  flex-shrink: 0;
  color: var(--text-muted);
  font-size: 12px;
  font-weight: 600;
}
.rule-preset-bar__select {
  flex: 1;
  max-width: 300px;
}
.rule-editor-section {
  padding: 13px 15px;
  margin-bottom: 10px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--surface-inset);
}
.rule-basic-top {
  display: flex;
  align-items: flex-start;
  gap: 14px;
  margin-bottom: 10px;
}
.rule-basic-top :deep(.ui-form-item) {
  margin-bottom: 0;
}
.rule-basic-name {
  flex: 1;
  min-width: 0;
}
.rule-basic-switch {
  flex-shrink: 0;
}
.rule-basic-switch :deep(.ui-form-item__content) {
  display: flex;
  align-items: center;
  min-height: 34px;
}
.rule-grid-3 {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
}
.rule-editor-heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 10px;
}
.rule-editor-heading h3 {
  margin: 0;
  color: var(--text-strong);
  font-size: 14px;
  white-space: nowrap;
}
.rule-heading-controls {
  display: inline-flex;
  align-items: center;
  flex-wrap: nowrap;
  gap: 8px;
  flex-shrink: 0;
}
.rule-match-label {
  color: var(--text-muted);
  font-size: 12px;
  white-space: nowrap;
}
.rule-match-select {
  width: 112px;
  flex-shrink: 0;
}
.rule-editor-form :deep(.ui-form-item) {
  margin-bottom: 10px;
  min-width: 0;
}
.rule-editor-section :deep(.ui-form-item:last-child) {
  margin-bottom: 0;
}
.rule-empty-inline {
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.6;
}
.visual-action-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.visual-action-item {
  padding: 10px 11px;
  border: 1px solid var(--border);
  border-radius: 8px;
  background: var(--surface);
}
.visual-action-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.visual-action-row :deep(.visual-action-type) {
  width: 214px;
  flex: 0 0 214px;
}
.visual-action-row :deep(.visual-action-target) {
  flex: 1 1 180px;
  min-width: 160px;
  width: auto;
}
.visual-action-row :deep(.visual-action-window) {
  width: 132px;
  flex: 0 0 132px;
}
.visual-action-remove {
  margin-left: auto;
  flex-shrink: 0;
}
.visual-action-hint {
  display: block;
  margin-top: 6px;
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.5;
}
.rule-advanced-panel {
  padding: 11px 15px;
  margin-bottom: 10px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--surface-inset);
}
.rule-advanced-panel summary {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  cursor: pointer;
  color: var(--text-strong);
  font-size: 13px;
  font-weight: 600;
}
.rule-advanced-panel summary small {
  color: var(--text-muted);
  font-weight: 400;
}
.rule-advanced-body {
  margin-top: 12px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.rule-advanced-body :deep(.ui-time-picker.ui-picker-box) {
  width: 100%;
}
.rule-trial-box {
  padding-top: 10px;
  border-top: 1px solid var(--border);
}
.visual-cond-placeholder {
  color: var(--text-muted);
  font-size: 12px;
  text-align: center;
}
@media (max-width: 640px) {
  .rule-basic-top {
    flex-direction: column;
    align-items: stretch;
    gap: 0;
  }
  .rule-grid-3 {
    grid-template-columns: minmax(0, 1fr);
  }
  .visual-action-type,
  .visual-action-window {
    width: 100%;
    flex: 1 1 100%;
  }
  .rule-editor-section {
    padding: 12px;
  }
}
.rule-help-alert {
  margin: 2px 0 14px;
}
.visual-cond-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: 100%;
}
.visual-cond-row {
  display: grid;
  grid-template-columns: minmax(140px, 1.35fr) 140px minmax(110px, 1fr) auto;
  gap: 8px;
  align-items: center;
  width: 100%;
}
.visual-cond-row--action {
  grid-template-columns: minmax(200px, 280px) max-content;
}
.rule-trial-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
}
.rule-trial-result {
  margin: 10px 0 0;
  color: var(--text);
  font-size: 13px;
}
.rule-trial-hint {
  display: block;
  margin-top: 8px;
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.5;
}
.visual-cond-row :deep(.ui-select) {
  width: 100% !important;
}
@media (max-width: 640px) {
  .visual-cond-row {
    grid-template-columns: minmax(0, 1fr);
  }
}
.visual-cond-actions {
  display: flex;
  gap: 8px;
}
.rules-search {
  width: 240px;
}
.rules-status-select {
  width: 140px;
}
@media (max-width: 640px) {
  .rules-search,
  .rules-status-select {
    width: 100%;
  }
}
</style>
