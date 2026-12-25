<script setup>
import { can } from '../permissions'
import { takeNavigation } from '../router/paths'
// 页面统一接收父级导航事件，避免多根节点透传监听器警告。
defineEmits(['navigate'])
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { UiMessage, UiMessageBox } from '../ui/feedback.js'
import { api, isAbort, notifyError, parseJSON, pretty } from '../api'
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
const readonly = ref(false)
const loading = ref(false)
const prompt = ref('')
const draft = ref(null)
const draftPresentation = ref(null)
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
const fieldDescriptions = [
  { field: 'name', meaning: '规则名称，只用于识别和审计。', example: '高温烟雾复合告警' },
  {
    field: 'description',
    meaning: '用中文解释这条规则为什么存在、命中后意味着什么。结构化数据不使用注释字段。',
    example: '温度过高且烟雾信号同时出现'
  },
  { field: 'productId', meaning: '可选的物模型产品标识；填写后只对该产品的设备计算。', example: 'smoke-detector-v1' },
  { field: 'alarmType', meaning: '命中后生成的告警类型。', example: 'FIRE_RISK' },
  { field: 'level', meaning: '告警等级：CRITICAL / HIGH / MEDIUM / LOW / INFO。', example: 'HIGH' },
  { field: 'match', meaning: 'all=全部条件满足；any=任一条件满足。', example: 'all' },
  { field: 'conditions', meaning: '触发条件数组；按 match 字段组合。', example: '[{"field":"temperature","operator":">","value":80}]' },
  {
    field: 'conditions[].field',
    meaning: '标准消息字段；不写前缀时优先读取 properties，也可写 properties./tags./event.。',
    example: 'temperature'
  },
  { field: 'conditions[].operator', meaning: '比较方式，如 eq、gt、gte、lt、contains、in、exists。', example: '>' },
  { field: 'conditions[].value', meaning: '和设备上报值比较的目标值，类型要和物模型一致。', example: '80' },
  { field: 'durationSeconds', meaning: '条件连续满足多少秒后触发；0 表示立即触发。', example: '30' },
  { field: 'activeStart', meaning: '可选生效开始时间（HH:MM）；与 activeEnd 同时设置时仅在时段内生效。', example: '08:00' },
  { field: 'activeEnd', meaning: '可选生效结束时间（HH:MM）；可跨午夜，如 22:00 至 06:00。', example: '22:00' },
  { field: 'recovery', meaning: '恢复条件数组，满足后关闭规则告警。', example: 'temperature < 70' },
  { field: 'recovery[].field', meaning: '恢复判断读取的标准消息字段，字段路径规则与触发条件相同。', example: 'temperature' },
  { field: 'recovery[].operator', meaning: '恢复判断使用的比较方式。', example: 'lt' },
  { field: 'recovery[].value', meaning: '恢复判断的目标值，类型应与设备上报值一致。', example: '70' },
  {
    field: 'actions',
    meaning: '告警命中后的联动动作数组（最多 4 条），支持停用设备、查询设备、下载时段日志、打开业务页面。',
    example: '[{"type":"DISABLE_DEVICE"},{"type":"DOWNLOAD_LOGS","windowMinutes":30}]'
  },
  {
    field: 'actions[].type',
    meaning: '联动类型：DISABLE_DEVICE / QUERY_DEVICE / DOWNLOAD_LOGS / OPEN_PAGE。',
    example: 'DOWNLOAD_LOGS'
  },
  {
    field: 'actions[].deviceId',
    meaning: '可选目标设备编号；留空表示当前触发告警的设备。',
    example: 'dev-pump-01'
  },
  {
    field: 'actions[].windowMinutes',
    meaning: 'DOWNLOAD_LOGS 下载告警前多少分钟的原始报文（1–10080，默认 30）。',
    example: '30'
  },
  { field: 'actions[].page', meaning: 'OPEN_PAGE 要打开的平台页面代码，不能填写外部 URL。', example: 'alarms' },
  {
    field: 'expression',
    meaning: '可选规则引擎表达式；填写后运行时优先使用它，智能草稿默认不启用。',
    example: 'Properties["temperature"] > 80'
  },
  { field: 'enabled', meaning: '是否参与实时告警计算；智能生成的规则默认关闭。', example: 'false' }
]
const blank = () => ({
  id: '',
  name: '',
  description: '',
  alarmType: 'FIRE_RISK',
  level: 'HIGH',
  productId: '',
  match: 'all',
  expression: '',
  genginePlaceholder: '',
  conditions: pretty([{ field: 'temperature', operator: '>', value: 80 }]),
  recovery: '[]',
  actions: '[]',
  durationSeconds: 0,
  cooldownSeconds: 0,
  activeStart: '',
  activeEnd: '',
  enabled: true
})
const form = reactive(blank())
const editorMode = ref('visual')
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
  { label: '停用设备', value: 'DISABLE_DEVICE', hint: '命中时自动停用目标设备并置为离线' },
  { label: '查询特定设备', value: 'QUERY_DEVICE', hint: '自动跳转到设备管理并打开目标设备详情' },
  { label: '下载时段日志到本地', value: 'DOWNLOAD_LOGS', hint: '自动打包下载告警前指定时段的原始报文 ZIP' },
  { label: '打开业务页面', value: 'OPEN_PAGE', hint: '自动跳转到指定平台页面' }
]
const logWindowOptions = [
  { label: '告警前 5 分钟', value: 5 },
  { label: '告警前 15 分钟', value: 15 },
  { label: '告警前 30 分钟', value: 30 },
  { label: '告警前 1 小时', value: 60 },
  { label: '告警前 3 小时', value: 180 },
  { label: '告警前 24 小时', value: 1440 }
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

function visualSupported() {
  try {
    if (form.expression?.trim()) return false
    const lists = [form.conditions, form.recovery, form.actions].map(raw => JSON.parse(raw || '[]'))
    return (
      lists.every(Array.isArray) &&
      lists[2].every(a => {
        const type = String(a?.type || '').trim().toUpperCase()
        if (!supportedVisualActionTypes.has(type)) return false
        return type !== 'OPEN_PAGE' || Boolean(a.page)
      }) &&
      [...lists[0], ...lists[1]].every(
        c =>
          conditionOperators.some(op => op.value === c.operator) &&
          (c.operator === 'exists' ||
            typeof c.value === 'number' ||
            typeof c.value === 'boolean' ||
            (typeof c.value === 'string' && parseScalar(c.value) === c.value))
      )
    )
  } catch {
    return false
  }
}
function normalizeVisualAction(a = {}) {
  const type = String(a.type || 'DOWNLOAD_LOGS').trim().toUpperCase()
  return {
    type: supportedVisualActionTypes.has(type) ? type : 'OPEN_PAGE',
    page: a.page || 'alarms',
    deviceId: a.deviceId || '',
    windowMinutes: Number(a.windowMinutes) || 30
  }
}
function loadVisualFromForm() {
  try {
    const cond = JSON.parse(form.conditions || '[]')
    visualConditions.value = Array.isArray(cond)
      ? cond.map(c => ({ field: c.field || '', operator: c.operator || '>', value: c.value ?? '' }))
      : []
  } catch {
    visualConditions.value = []
  }
  try {
    const rec = JSON.parse(form.recovery || '[]')
    visualRecovery.value = Array.isArray(rec)
      ? rec.map(c => ({ field: c.field || '', operator: c.operator || '<', value: c.value ?? '' }))
      : []
  } catch {
    visualRecovery.value = []
  }
  try {
    const acts = JSON.parse(form.actions || '[]')
    visualActions.value = Array.isArray(acts) ? acts.map(normalizeVisualAction) : []
  } catch {
    visualActions.value = []
  }
}

function serializeVisualAction(a) {
  const type = String(a?.type || '').trim().toUpperCase()
  if (type === 'OPEN_PAGE') return a.page ? { type: 'OPEN_PAGE', page: a.page } : null
  if (type === 'DISABLE_DEVICE' || type === 'QUERY_DEVICE') {
    const deviceId = String(a.deviceId || '').trim()
    return deviceId ? { type, deviceId } : { type }
  }
  if (type === 'DOWNLOAD_LOGS') {
    const deviceId = String(a.deviceId || '').trim()
    const windowMinutes = Math.min(10080, Math.max(1, Number(a.windowMinutes) || 30))
    return deviceId ? { type, deviceId, windowMinutes } : { type, windowMinutes }
  }
  return null
}

function addVisualAction() {
  if (visualActions.value.length >= 4) return UiMessage.warning('每条规则最多配置 4 个联动动作')
  visualActions.value.push(normalizeVisualAction({ type: 'DOWNLOAD_LOGS', windowMinutes: 30 }))
}

function syncVisualToForm() {
  form.conditions = pretty(
    visualConditions.value
      .filter(c => String(c.field || '').trim())
      .map(c => ({
        field: String(c.field).trim(),
        operator: c.operator || '>',
        value: c.operator === 'exists' ? true : parseScalar(c.value)
      }))
  )
  form.recovery = pretty(
    visualRecovery.value
      .filter(c => String(c.field || '').trim())
      .map(c => ({
        field: String(c.field).trim(),
        operator: c.operator || '<',
        value: c.operator === 'exists' ? true : parseScalar(c.value)
      }))
  )
  form.actions = pretty(visualActions.value.map(serializeVisualAction).filter(Boolean))
}

const advancedSummary = computed(() => {
  const parts = []
  const recCount = editorMode.value === 'visual' ? visualRecovery.value.filter(c => String(c.field || '').trim()).length : 0
  if (recCount > 0) parts.push(`${recCount} 条恢复条件`)
  if (Number(form.durationSeconds) > 0) parts.push(`持续 ${form.durationSeconds}s`)
  if (Number(form.cooldownSeconds) > 0) parts.push(`冷却 ${form.cooldownSeconds}s`)
  if (form.activeStart || form.activeEnd) parts.push(`${form.activeStart || '00:00'}–${form.activeEnd || '24:00'}`)
  return parts.length ? parts.join(' · ') : '默认立即触发、全天生效'
})

function switchEditorMode(mode) {
  if (mode === 'visual' && !visualSupported()) return UiMessage.warning('请在高级模式编辑当前表达式、数组或特殊类型条件')
  if (mode === 'json' && editorMode.value === 'visual') syncVisualToForm()
  if (mode === 'visual' && editorMode.value === 'json') loadVisualFromForm()
  editorMode.value = mode
}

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
    conditions: pretty(d.conditions),
    recovery: pretty(d.recovery),
    actions: pretty(d.actions),
    durationSeconds: d.durationSeconds,
    cooldownSeconds: d.cooldownSeconds,
    enabled: false
  })
  loadVisualFromForm()
  selectedPreset.value = ''
  UiMessage.success(`已填入预设“${preset.label}”（默认草稿，可按现场阈值调整后保存）`)
}

// 编辑弹窗关闭前检查未保存的修改；只读查看不会产生修改。
const formGuard = trackDialogForm(dialog, () => form)
async function closeEditor() {
  if (await confirmClose(formGuard.dirty())) dialog.value = false
}
const fieldKinds = { property: '属性', event: '事件', eventField: '事件字段' }
const productFields = ref([])
const fieldPick = ref('')
const fieldsLoader = useListLoader()
// The selected product's thing-model fields help write conditions; the
// conditions themselves stay editable JSON.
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
  if (editorMode.value === 'visual') {
    visualConditions.value.push(condition)
    return
  }
  let conditions
  try {
    conditions = parseJSON(form.conditions || '[]', '触发条件')
  } catch (error) {
    notifyError(error)
    return
  }
  if (!Array.isArray(conditions)) conditions = []
  form.conditions = pretty([...conditions, condition.operator === 'exists' ? { field, operator: 'exists' } : condition])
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

function open(value, presentation = null) {
  for (const key of Object.keys(form)) delete form[key]
  Object.assign(
    form,
    blank(),
    value
      ? {
          ...value,
          activeStart: value.activeStart || '',
          activeEnd: value.activeEnd || '',
          conditions: pretty(value.conditions || (value.expression ? [] : [{ field: 'temperature', operator: '>', value: 80 }])),
          recovery: pretty(value.recovery || []),
          actions: pretty(value.actions || []),
          expression: value.expression || '',
          genginePlaceholder: presentation?.genginePlaceholder || value.genginePlaceholder || ''
        }
      : {}
  )
  editorMode.value = visualSupported() ? 'visual' : 'json'
  trialDevice.value = ''
  trial.value = null
  loadVisualFromForm()
  readonly.value = false
  dialog.value = true
}

function view(value) {
  open(value)
  readonly.value = true
}

function startEdit() {
  readonly.value = false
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
  if (editorMode.value === 'visual') syncVisualToForm()
  try {
    const value = {
      ...form,
      expression: form.expression.trim(),
      activeStart: String(form.activeStart || '').trim(),
      activeEnd: String(form.activeEnd || '').trim(),
      conditions: parseJSON(form.conditions || '[]', '触发条件'),
      recovery: parseJSON(form.recovery || '[]', '恢复条件'),
      actions: parseJSON(form.actions || '[]', '联动动作'),
      durationSeconds: Number(form.durationSeconds) || 0,
      cooldownSeconds: Number(form.cooldownSeconds) || 0
    }
    if (!Array.isArray(value.conditions) || !Array.isArray(value.recovery) || !Array.isArray(value.actions))
      throw new Error('条件、恢复条件和联动动作必须是结构化数据数组')
    if (!value.expression && !value.conditions.length) throw new Error('规则引擎表达式与条件结构化数据至少填写一种')
    if (preview === true) {
      const body = JSON.stringify({ rule: value, deviceId: trialDevice.value })
      const result = await api('/api/v1/rules/preview', { method: 'POST', body })
      if (dialog.value && trialDevice.value === JSON.parse(body).deviceId) trial.value = result
      return
    }
    const id = value.id
    delete value.id
    delete value.genginePlaceholder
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

function openDraft() {
  draftError.value = ''
  draftDialog.value = true
  draftPresentation.value = null
}

async function createDraft() {
  if (!prompt.value.trim()) {
    draftError.value = '请输入规则要求'
    return
  }
  drafting.value = true
  draftError.value = ''
  draft.value = null
  try {
    const data = await api('/api/v1/ai/rule-draft', { method: 'POST', body: JSON.stringify({ text: prompt.value.trim() }) })
    draft.value = data.draft
    draftPresentation.value = data.presentation || null
  } catch (e) {
    draftError.value = e?.message || String(e)
    notifyError(e)
  } finally {
    drafting.value = false
  }
}

function useDraft() {
  open({ ...draft.value, id: '', enabled: false }, draftPresentation.value)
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
    { key: 'view', label: '详情', onClick: () => view(row) },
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

  <ui-dialog v-model="draftDialog" title="智能规则草稿" width="min(720px, 94vw)">
    <ui-input v-model="prompt" type="textarea" :rows="6" placeholder="例如：东区烟感温度超过八十度且检测到烟雾，触发高级别火警。" />
    <ui-button v-permission="'POST /api/v1/ai/rule-draft'" class="top-gap" type="primary" :loading="drafting" @click="createDraft"
      >生成草稿</ui-button
    >
    <ui-alert
      v-if="draftError"
      class="top-gap"
      type="error"
      :closable="false"
      show-icon
      title="规则草稿生成失败"
      :description="draftError"
    />
    <ui-card v-if="draft" shadow="never" class="inner-card top-gap">
      <ui-descriptions :column="1">
        <ui-descriptions-item label="规则名称">{{ draft.name || '未命名' }}</ui-descriptions-item>
        <ui-descriptions-item label="规则含义">{{ draft.description || '智能未提供说明，请在编辑页补充。' }}</ui-descriptions-item>
        <ui-descriptions-item label="告警类型">{{ alarmType(draft.alarmType) }}</ui-descriptions-item>
        <ui-descriptions-item label="告警等级">{{ label(alarmLevels, draft.level, '未设置') }}</ui-descriptions-item>
        <ui-descriptions-item label="启用状态">待人工确认</ui-descriptions-item>
      </ui-descriptions>
      <ui-alert
        class="top-gap"
        title="结构化数据不支持标准注释"
        description="可执行结构化数据保持纯净；字段含义、条件运算符和规则引擎替代写法在下面单独展示，避免把说明误当成运行字段。"
        type="info"
        :closable="false"
        show-icon
      />
      <ui-form label-position="top" class="top-gap">
        <ui-form-item label="智能生成的规则配置"
          ><ui-input :model-value="draftPresentation?.json || pretty(draft)" type="textarea" :rows="12" readonly
        /></ui-form-item>
        <ui-form-item label="可选规则引擎表达式（默认注释展示，不会自动启用）"
          ><ui-input
            :model-value="draftPresentation?.genginePlaceholder || '// 载入编辑器后查看等价 Gengine 表达式'"
            type="textarea"
            :rows="5"
            readonly
        /></ui-form-item>
      </ui-form>
      <div class="rule-help-title">字段说明</div>
      <ui-table :data="draftPresentation?.fieldDescriptions || fieldDescriptions" size="small" border class="top-gap">
        <ui-table-column prop="field" label="字段" width="210" />
        <ui-table-column prop="meaning" label="含义" min-width="300" />
        <ui-table-column prop="example" label="示例" min-width="180" />
      </ui-table>
      <ui-button @click="useDraft">载入草稿并编辑</ui-button>
    </ui-card>
    <template #footer><ui-button @click="draftDialog = false">关闭</ui-button></template>
  </ui-dialog>

  <ui-dialog
    :model-value="dialog"
    :title="readonly ? `规则详情 · ${form.name}` : form.id ? `编辑规则 · ${form.name}` : '手动添加规则'"
    width="min(740px, 94vw)"
    destroy-on-close
    @update:model-value="value => value || closeEditor()"
  >
    <ui-form :model="form" label-position="top" :disabled="readonly" class="rule-editor-form">
      <div v-if="!readonly && !form.id" class="rule-preset-bar">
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
            <ui-select v-if="editorMode === 'visual'" v-model="form.match" size="small" class="rule-match-select" aria-label="条件关系">
              <ui-option label="全部满足" value="all" />
              <ui-option label="任一满足" value="any" />
            </ui-select>
            <ui-radio-group :model-value="editorMode" size="small" @update:model-value="switchEditorMode">
              <ui-radio-button value="visual">可视化</ui-radio-button>
              <ui-radio-button value="json">JSON</ui-radio-button>
            </ui-radio-group>
          </div>
        </div>

        <ui-form-item v-if="!readonly && productFields.length" label="从模板物模型插入字段">
          <ui-select v-model="fieldPick" filterable placeholder="选择属性或事件，追加一条触发条件" @update:model-value="insertField">
            <ui-option
              v-for="item in productFields"
              :key="`${item.kind}:${item.field}`"
              :label="fieldLabel(item)"
              :value="`${item.kind}:${item.field}`"
            />
          </ui-select>
        </ui-form-item>

        <template v-if="editorMode === 'visual'">
          <div class="visual-cond-list">
            <div v-for="(row, idx) in visualConditions" :key="idx" class="visual-cond-row">
              <ui-input v-model="row.field" placeholder="字段名，如 temperature / smoke" />
              <ui-select v-model="row.operator">
                <ui-option v-for="op in conditionOperators" :key="op.value" :label="op.label" :value="op.value" />
              </ui-select>
              <ui-input v-if="row.operator !== 'exists'" v-model="row.value" placeholder="阈值，如 80 / true" />
              <span v-else class="visual-cond-placeholder">无需阈值</span>
              <ui-button v-if="!readonly" size="small" plain type="danger" @click="visualConditions.splice(idx, 1)">删除</ui-button>
            </div>
            <div v-if="!readonly" class="visual-cond-actions">
              <ui-button size="small" @click="visualConditions.push({ field: '', operator: '>', value: '' })">+ 添加条件</ui-button>
            </div>
          </div>
        </template>

        <template v-else>
          <ui-form-item label="规则引擎表达式（可选，填入后优先执行）">
            <ui-input
              v-model="form.expression"
              type="textarea"
              :rows="3"
              :placeholder="form.genginePlaceholder || '例如：Properties[temperature] > 80 && Properties[smoke] == true'"
            />
          </ui-form-item>
          <ui-form-item label="触发条件 JSON">
            <ui-input v-model="form.conditions" type="textarea" :rows="4" placeholder='[{"field":"temperature","operator":">","value":80}]' />
          </ui-form-item>
          <ui-form-item label="恢复条件 JSON（可选）">
            <ui-input v-model="form.recovery" type="textarea" :rows="3" placeholder='[{"field":"temperature","operator":"<","value":70}]' />
          </ui-form-item>
          <ui-form-item label="联动动作 JSON（可选）">
            <div class="rule-action-field">
              <ui-input
                v-model="form.actions"
                type="textarea"
                :rows="3"
                placeholder='[{"type":"DISABLE_DEVICE"},{"type":"DOWNLOAD_LOGS","windowMinutes":30}]'
              />
              <small>支持 DISABLE_DEVICE、QUERY_DEVICE、DOWNLOAD_LOGS、OPEN_PAGE（最多 4 项）。</small>
            </div>
          </ui-form-item>
        </template>
      </section>

      <section v-if="editorMode === 'visual'" class="rule-editor-section">
        <div class="rule-editor-heading">
          <h3>命中后联动动作（可选）</h3>
          <ui-button v-if="!readonly && visualActions.length < 4" size="small" @click="addVisualAction">+ 添加联动</ui-button>
        </div>
        <div v-if="!visualActions.length" class="rule-empty-inline">
          未配置联动动作。可添加自动停用设备、查询特定设备、下载告警时段日志到本地或打开业务页面。
        </div>
        <div v-else class="visual-action-list">
          <div v-for="(act, idx) in visualActions" :key="idx" class="visual-action-item">
            <div class="visual-action-row">
              <ui-select v-model="act.type" class="visual-action-type" aria-label="联动动作类型">
                <ui-option v-for="t in actionTypes" :key="t.value" :label="t.label" :value="t.value" />
              </ui-select>

              <template v-if="act.type === 'OPEN_PAGE'">
                <ui-select v-model="act.page" class="visual-action-target" aria-label="目标页面">
                  <ui-option v-for="p in actionPages" :key="p.value" :label="`打开${p.label}`" :value="p.value" />
                </ui-select>
              </template>

              <template v-else-if="act.type === 'DISABLE_DEVICE' || act.type === 'QUERY_DEVICE'">
                <DeviceFilterSelect
                  v-model="act.deviceId"
                  class="visual-action-target"
                  placeholder="留空为当前触发设备，可搜索指定设备"
                />
              </template>

              <template v-else-if="act.type === 'DOWNLOAD_LOGS'">
                <DeviceFilterSelect
                  v-model="act.deviceId"
                  class="visual-action-target"
                  placeholder="留空为当前触发设备，可指定设备"
                />
                <ui-select v-model="act.windowMinutes" class="visual-action-window" aria-label="日志时间范围">
                  <ui-option v-for="opt in logWindowOptions" :key="opt.value" :label="opt.label" :value="opt.value" />
                </ui-select>
              </template>

              <ui-button v-if="!readonly" size="small" plain type="danger" @click="visualActions.splice(idx, 1)">删除</ui-button>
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
          <ui-form-item v-if="editorMode === 'visual'" label="自动恢复条件（满足后自动消警）">
            <div class="visual-cond-list">
              <div v-for="(row, idx) in visualRecovery" :key="idx" class="visual-cond-row">
                <ui-input v-model="row.field" placeholder="字段名，如 temperature" />
                <ui-select v-model="row.operator">
                  <ui-option v-for="op in conditionOperators" :key="op.value" :label="op.label" :value="op.value" />
                </ui-select>
                <ui-input v-if="row.operator !== 'exists'" v-model="row.value" placeholder="恢复阈值，如 60" />
                <span v-else class="visual-cond-placeholder">无需阈值</span>
                <ui-button v-if="!readonly" size="small" plain type="danger" @click="visualRecovery.splice(idx, 1)">删除</ui-button>
              </div>
              <div v-if="!readonly" class="visual-cond-actions">
                <ui-button size="small" @click="visualRecovery.push({ field: '', operator: '<', value: '' })">+ 添加恢复条件</ui-button>
              </div>
            </div>
          </ui-form-item>

          <div class="form-grid">
            <ui-form-item label="持续防抖（秒）"><ui-input-number v-model="form.durationSeconds" :min="0" /></ui-form-item>
            <ui-form-item label="冷却周期（秒）"><ui-input-number v-model="form.cooldownSeconds" :min="0" :max="604800" /></ui-form-item>
            <ui-form-item label="生效开始时间">
              <ui-time-picker v-model="form.activeStart" clearable placeholder="留空全天生效" aria-label="生效开始时间" />
            </ui-form-item>
            <ui-form-item label="生效结束时间">
              <ui-time-picker v-model="form.activeEnd" clearable placeholder="可跨午夜，如 06:00" aria-label="生效结束时间" />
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

      <details v-if="editorMode === 'json'" class="rule-field-reference">
        <summary>查看结构化数据字段说明 <small>填写 JSON 时参考</small></summary>
        <div class="rule-reference-scroll">
          <ui-table :data="fieldDescriptions" size="small" border class="top-gap">
            <ui-table-column prop="field" label="字段" width="210" />
            <ui-table-column prop="meaning" label="含义" min-width="300" />
            <ui-table-column prop="example" label="示例" min-width="180" />
          </ui-table>
        </div>
        <div class="rule-reference-cards">
          <article v-for="item in fieldDescriptions" :key="item.field">
            <strong>{{ item.field }}</strong>
            <p>{{ item.meaning }}</p>
            <small>示例：{{ item.example }}</small>
          </article>
        </div>
      </details>
    </ui-form>
    <template #footer
      ><ui-button @click="closeEditor">{{ readonly ? '关闭' : '取消' }}</ui-button
      ><ui-button v-permission="'PUT /api/v1/rules/:id'" v-if="readonly" type="primary" @click="startEdit">编辑</ui-button
      ><ui-button v-permission="['POST /api/v1/rules', 'PUT /api/v1/rules/:id']" v-if="!readonly" type="primary" @click="save"
        >保存规则</ui-button
      ></template
    >
  </ui-dialog>
</template>

<style scoped>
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
  align-items: flex-end;
  gap: 14px;
}
.rule-basic-name {
  flex: 1;
  min-width: 0;
}
.rule-basic-switch {
  flex-shrink: 0;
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
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 10px;
}
.rule-editor-heading h3 {
  margin: 0;
  color: var(--text-strong);
  font-size: 14px;
}
.rule-heading-controls {
  display: flex;
  align-items: center;
  gap: 8px;
}
.rule-match-select {
  width: 112px;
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
  line-height: 1.5;
}
.visual-action-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.visual-action-item {
  padding: 9px 10px;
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
.visual-action-type {
  width: 168px;
  flex-shrink: 0;
}
.visual-action-target {
  flex: 1;
  min-width: 170px;
}
.visual-action-window {
  width: 136px;
  flex-shrink: 0;
}
.visual-action-hint {
  display: block;
  margin-top: 5px;
  color: var(--text-muted);
  font-size: 12px;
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
.rule-trial-box {
  padding-top: 10px;
  border-top: 1px solid var(--border);
}
.visual-cond-placeholder {
  color: var(--text-muted);
  font-size: 12px;
  text-align: center;
}
.rule-action-field {
  display: grid;
  width: 100%;
  gap: 7px;
}
.rule-action-field small {
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.5;
}
.rule-field-reference {
  padding: 13px 16px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--surface-inset);
}
.rule-field-reference summary {
  cursor: pointer;
  color: var(--text-strong);
  font-size: 13px;
  font-weight: 700;
}
.rule-field-reference summary small {
  margin-left: 8px;
  color: var(--text-muted);
  font-weight: 400;
}
.rule-field-reference :deep(.ui-table) {
  max-width: 100%;
}
.rule-reference-scroll {
  max-width: 100%;
  overflow-x: auto;
}
.rule-reference-cards {
  display: none;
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
  }
  .rule-editor-section {
    padding: 12px;
  }
  .rule-field-reference {
    padding: 12px;
  }
  .rule-field-reference summary small {
    display: block;
    margin: 3px 0 0;
  }
  .rule-reference-scroll {
    display: none;
  }
  .rule-reference-cards {
    display: grid;
    gap: 8px;
    margin-top: 12px;
  }
  .rule-reference-cards article {
    padding: 10px;
    border: 1px solid var(--border);
    border-radius: 7px;
    background: var(--surface);
  }
  .rule-reference-cards strong {
    display: block;
    color: var(--text-strong);
    font-size: 12px;
    overflow-wrap: anywhere;
  }
  .rule-reference-cards p {
    margin: 5px 0;
    color: var(--text-secondary);
    font-size: 12px;
    line-height: 1.55;
  }
  .rule-reference-cards small {
    display: block;
    color: var(--text-muted);
    font-size: 11px;
    line-height: 1.5;
    overflow-wrap: anywhere;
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
