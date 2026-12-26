<script setup>
import { can, permissionState } from '../permissions'
import { takeNavigation } from '../router/paths'
// 页面统一接收父级导航事件，避免多根节点透传监听器警告。
const emit = defineEmits(['navigate'])
import { computed, onBeforeUnmount, onMounted, reactive, ref, toRef, watch } from 'vue'
import { UiMessage } from '../ui/feedback.js'
import { api, apiBlob, formatTime, isAbort, notifyError, pretty } from '../api'
import { downloadWithProgress, transferText } from '../transfer'
import { useListLoader } from '../composables/useListLoader'
import { usePageState } from '../composables/usePageState.js'
import { confirmClose } from '../composables/unsavedGuard.js'
import DeviceFilterSelect from '../components/DeviceFilterSelect.vue'
import { confirmDelete } from '../deleteAction'
import { alarmNavigation, alarmQuery } from '../alarmNavigation'
const canAcknowledgeAlarm = status => status === 'ACTIVE'
import {
  alarmLevel,
  alarmLevels,
  alarmSources,
  alarmStatuses,
  alarmStatusTones,
  alarmType,
  dispositionResults,
  label,
  requiresVerification,
  rootCauseCategories,
  tagType,
  tone
} from '../labels'
import { Download, FileText, RefreshCw } from '@lucide/vue'
import DataTableCard from '../components/layout/DataTableCard.vue'
import RowActions from '../components/layout/RowActions.vue'
import StatusDot from '../components/layout/StatusDot.vue'
import FailedNotifications from '../components/FailedNotifications.vue'
import AlarmNotifications from '../components/AlarmNotifications.vue'
import AlarmDisposition from '../components/AlarmDisposition.vue'
import AlarmAttachments from '../components/AlarmAttachments.vue'
import AlarmLinkedCameras from '../components/AlarmLinkedCameras.vue'
import AlarmLocation from '../components/AlarmLocation.vue'
import AiAnalysisQuality from '../components/AiAnalysisQuality.vue'
import { usePagedList } from '../composables/usePagedList'
import { useMediaQuery } from '../composables/useMediaQuery'
import { useRealtime } from '../composables/useRealtime'

const isMobile = useMediaQuery('(max-width: 767px)')

const filters = reactive({ status: '', level: '', deviceId: '', rootCauseCategory: '' })
const items = ref([])
const loading = ref(false)
const detail = ref(null)
const detailVisible = ref(false)
const detailTab = ref('overview')
const failuresVisible = ref(false)
const qualityVisible = ref(false)
const complianceVisible = ref(false)
const complianceLoading = ref(false)
const complianceReport = ref(null)
const complianceMonth = ref('')
const analysis = ref(null)
const analysisLoading = ref(false)
const analysisProgress = ref(null)
const actionPending = reactive({})
const page = ref(1)
const pageSize = ref(10)
const total = ref(0)
let analysisPollTimer = 0
let analysisViewToken = 0
const mediaRefresh = useListLoader()
const loader = useListLoader(loading)
const statisticsLoader = useListLoader()
const loadError = ref('')
const opening = ref('')
const dispositionPanel = ref(null)
// 筛选、页码写入地址和会话存储，刷新或切换菜单回来后保持。
usePageState('alarms', {
  status: toRef(filters, 'status'),
  level: toRef(filters, 'level'),
  deviceId: toRef(filters, 'deviceId'),
  rootCauseCategory: toRef(filters, 'rootCauseCategory'),
  page,
  pageSize
})

// 进度与剩余时间只显示服务端返回的值；提交后、服务端回复前不显示估算。
const hasProgress = computed(() => Number.isFinite(Number(analysisProgress.value?.progress)) && analysisProgress.value?.progress != null)
const progressPercent = computed(() => Math.max(0, Math.min(100, Number(analysisProgress.value?.progress || 0))))
const progressStatus = computed(() =>
  analysisProgress.value?.status === 'failed' ? 'exception' : analysisProgress.value?.status === 'succeeded' ? 'success' : undefined
)

async function load(resetPage = false) {
  if (resetPage) page.value = 1
  try {
    const q = alarmQuery(filters, page.value, pageSize.value)
    const d = await loader.run(signal => api('/api/v1/alarms?' + q, { signal }))
    items.value = d.items || []
    total.value = Number(d.total ?? d.count ?? items.value.length)
    loadError.value = ''
    void loadStatistics()
  } catch (e) {
    if (!isAbort(e)) loadError.value = e?.message || '告警读取失败'
  }
}

// 近 30 天核实统计，与列表使用同一组筛选条件。
const statistics = ref(null)
const statisticsError = ref(false)
const exporting = ref(false)
// 导出与月报的已接收进度，只在下载期间显示在按钮上。
const transferProgress = ref('')
const reporting = ref(false)
// 月报默认上一个月（北京时间），并提供近 12 个月中文选项避免原生英文 month 输入框截断重叠。
const reportMonthOptions = (() => {
  const list = []
  const base = new Date(Date.now() + 8 * 3600_000)
  base.setUTCDate(1)
  for (let i = 0; i < 12; i++) {
    const d = new Date(Date.UTC(base.getUTCFullYear(), base.getUTCMonth() - i, 1))
    const ym = d.toISOString().slice(0, 7)
    const [y, m] = ym.split('-')
    list.push({ value: ym, label: `${y} 年 ${m} 月` })
  }
  return list
})()
const reportMonth = ref(reportMonthOptions[1]?.value || reportMonthOptions[0]?.value || '')
complianceMonth.value = reportMonthOptions[0]?.value || ''

async function openComplianceDialog() {
  complianceVisible.value = true
  await loadComplianceReport()
}
async function loadComplianceReport() {
  complianceLoading.value = true
  try {
    const q = complianceMonth.value ? `?month=${encodeURIComponent(complianceMonth.value)}` : ''
    complianceReport.value = await api(`/api/v1/reports/fire-compliance${q}`)
  } catch (e) {
    complianceReport.value = null
    notifyError(e)
  } finally {
    complianceLoading.value = false
  }
}
async function downloadCompliance(format) {
  const m = complianceMonth.value || reportMonthOptions[0]?.value || ''
  try {
    await downloadWithProgress(
      `/api/v1/reports/fire-compliance?month=${encodeURIComponent(m)}&format=${encodeURIComponent(format)}`,
      `消防合规SLA报表-${m}.${format}`
    )
  } catch (e) {
    notifyError(e)
  }
}
function reportQuery() {
  const q = new URLSearchParams()
  for (const key of ['status', 'level', 'deviceId', 'rootCauseCategory']) if (filters[key]) q.set(key, filters[key])
  return q.toString()
}
async function loadStatistics() {
  try {
    statistics.value = await statisticsLoader.run(signal => api('/api/v1/alarms/statistics/disposition?' + reportQuery(), { signal }))
    statisticsError.value = false
  } catch (error) {
    if (isAbort(error)) return
    statistics.value = null
    statisticsError.value = true
  }
}
const formatDuration = ms => {
  const minutes = Math.round(Number(ms || 0) / 60000)
  if (!ms) return '—'
  if (minutes < 1) return '不足 1 分钟'
  return minutes < 60 ? `${minutes} 分钟` : `${(minutes / 60).toFixed(1)} 小时`
}
async function downloadMonthly() {
  if (!reportMonth.value) return
  reporting.value = true
  try {
    transferProgress.value = ''
    await downloadWithProgress(
      '/api/v1/alarms/reports/monthly?month=' + encodeURIComponent(reportMonth.value),
      `告警月报-${reportMonth.value}.pdf`,
      (loaded, total) => (transferProgress.value = transferText(loaded, total))
    )
  } catch (e) {
    notifyError(e)
  } finally {
    reporting.value = false
  }
}
async function exportAlarms() {
  exporting.value = true
  try {
    transferProgress.value = ''
    await downloadWithProgress(
      '/api/v1/alarms/export?' + reportQuery(),
      `告警导出-${new Date().toISOString().slice(0, 10)}.csv`,
      (loaded, total) => (transferProgress.value = transferText(loaded, total))
    )
  } catch (e) {
    notifyError(e)
  } finally {
    exporting.value = false
  }
}
function dispositionUpdated(updated) {
  if (updated && detail.value?.alarmId === updated.alarmId) detail.value = { ...detail.value, ...updated }
  void load()
}

const { changePage, changePageSize } = usePagedList(() => load(), { page, pageSize })

function stopAnalysisPolling() {
  if (analysisPollTimer) window.clearTimeout(analysisPollTimer)
  analysisPollTimer = 0
}

async function setDetailVisible(value) {
  if (!value && !(await confirmClose(dispositionPanel.value?.dirty?.(), '核实结论还未保存，关闭后将丢失。确定关闭？'))) return
  detailVisible.value = value
}
const detailOpen = computed(() => ['ACTIVE', 'ACKED'].includes(detail.value?.status))
const riskAlertType = value => ({ danger: 'error', warning: 'warning', success: 'success' })[tagType(value)] || 'info'

function handleDetailClosed() {
  // 关闭从深链接打开的详情后，地址回到告警列表。
  if (typeof window !== 'undefined' && window.location.pathname.startsWith('/alarms/')) window.history.replaceState(null, '', '/alarms')
  analysisViewToken += 1
  stopAnalysisPolling()
  releaseVisionThumbs()
  analysisLoading.value = false
  analysisProgress.value = null
}

// 研判结果按知识范围分开保存，这里说明当前显示的结果依据了哪些知识。
const evidenceLabels = {
  deviceCategory: '设备品类',
  faultCodes: '故障码',
  thingModelProperties: '物模型',
  code: '编码',
  name: '名称',
  type: '类型',
  unit: '单位',
  min: '下限',
  max: '上限',
  categoryCounts: '根因次数',
  windowDays: '天数',
  windowMinutes: '分钟数',
  windowHours: '小时数',
  recentCases: '核实记录',
  alarmId: '告警编号',
  deviceId: '设备编号',
  deviceName: '设备',
  alarmType: '告警类型',
  rootCauseCategory: '根因分类',
  rootCauseDetail: '核实详情',
  result: '核实结论',
  verifiedAt: '核实时间',
  notes: '备注',
  matchScope: '关联范围',
  triggeredLocalHour: '触发小时',
  timePeriodHint: '时段',
  last30dAlarms: '近30天告警',
  last30dFalseAlarms: '已核实误报',
  last30dRealFires: '已核实火警',
  samples: '样本数',
  firstValue: '起始值',
  lastValue: '最近值',
  minValue: '最低值',
  maxValue: '最高值',
  delta: '变化量',
  property: '测点',
  value: '数值',
  ts: '时间',
  concurrentPeerAlarms: '关联告警数',
  sameBuildingPeers: '同楼告警数',
  peers: '关联设备',
  sameBuilding: '同楼',
  lastTriggeredAt: '最近触发',
  hint: '提示',
  status: '状态',
  REAL_FIRE: '真实火情',
  FALSE_ALARM: '误报',
  CONSTRUCTION_DUST: '施工扬尘或油烟',
  SENSOR_POLLUTION: '传感器污染',
  PIPE_MICRO_LEAK: '管网微漏或稳压异常',
  POWER_FAULT: '供电或线路故障',
  EQUIPMENT_AGING: '设备老化或硬件故障',
  OTHER: '其他',
  same_device: '同一设备',
  same_alarm_type: '同类告警'
}
function evidenceRows(data, prefix = '') {
  return Object.entries(data || {}).flatMap(([key, value]) => {
    const label = prefix + (Array.isArray(data) ? String(Number(key) + 1) : evidenceLabels[key] || key)
    if (value && typeof value === 'object') return evidenceRows(value, label + ' · ')
    const display =
      typeof value === 'boolean'
        ? value
          ? '是'
          : '否'
        : typeof value === 'number' && (key.endsWith('At') || key === 'ts')
          ? formatTime(value)
          : evidenceLabels[value] || value
    return [{ label, display }]
  })
}
function trendPoints(data) {
  const values = (data?.points || []).map(p => Number(p.value)).filter(Number.isFinite)
  if (values.length < 2) return ''
  const min = Math.min(...values)
  const range = Math.max(...values) - min || 1
  return values.map((v, i) => `${4 + (312 * i) / (values.length - 1)},${73 - (66 * (v - min)) / range}`).join(' ')
}
function showEvidence(key) {
  const el = document.getElementById('analysis-evidence-' + key)
  if (el) {
    el.open = true
    el.scrollIntoView({ block: 'nearest' })
  }
}

function analysisKnowledgeText(item) {
  if (item?.knowledgeScope === 'alarm-handler') {
    const count = item.knowledgeDocuments?.length || 0
    return count ? `知识依据：告警研判智能体知识库，引用 ${count} 篇文档` : '知识依据：告警研判智能体知识库，未检索到匹配内容'
  }
  if (item?.knowledgeScope === 'legacy-tenant-knowledge') return '知识依据：早期结果，曾检索全租户知识库'
  return '知识依据：未引用知识库'
}

// 云端多模态视觉复核缩略图（仅展示随本轮研判提交的现场抓拍图，关闭详情时释放 Blob URL）
const visionThumbs = ref([])
let visionLoadSeq = 0
function releaseVisionThumbs() {
  visionLoadSeq++
  for (const item of visionThumbs.value) {
    if (item.url) URL.revokeObjectURL(item.url)
  }
  visionThumbs.value = []
}
const visionEvidenceImages = computed(() => {
  const ev = (analysis.value?.evidence || []).find(item => item.key === 'visualAttachments')
  return Array.isArray(ev?.data?.images) ? ev.data.images : []
})
watch(
  () => [detailVisible.value, detail.value?.alarmId, visionEvidenceImages.value.map(i => i.attachmentId).join(',')],
  async ([visible, alarmId]) => {
    releaseVisionThumbs()
    const seq = visionLoadSeq
    const imgs = visionEvidenceImages.value
    if (!visible || !alarmId || !imgs.length) return
    const loaded = (
      await Promise.all(
        imgs.slice(0, 2).map(async img => {
          try {
            const blob = await apiBlob(
              `/api/v1/alarms/${encodeURIComponent(alarmId)}/attachments/${encodeURIComponent(img.attachmentId)}?inline=1`
            )
            return { id: img.attachmentId, name: img.name || '抓拍图', url: URL.createObjectURL(blob) }
          } catch {
            return null
          }
        })
      )
    ).filter(Boolean)
    if (seq === visionLoadSeq && detailVisible.value && detail.value?.alarmId === alarmId) {
      visionThumbs.value = loaded
    } else {
      for (const item of loaded) URL.revokeObjectURL(item.url)
    }
  }
)
function formatRemaining(ms) {
  if (ms == null) return '研判进行中'
  const seconds = Math.ceil(Number(ms || 0) / 1000)
  if (seconds <= 0) return '即将完成'
  if (seconds < 60) return `预计还需约 ${seconds} 秒`
  return `预计还需约 ${Math.ceil(seconds / 60)} 分钟`
}

async function pollAnalysis(jobId, alarmId, viewToken = analysisViewToken) {
  if (viewToken !== analysisViewToken || !detailVisible.value) return
  try {
    const progress = await api(`/api/v1/ai/alarm-analysis/${encodeURIComponent(alarmId)}/progress/${encodeURIComponent(jobId)}`)
    if (viewToken !== analysisViewToken || !detailVisible.value) return
    analysisProgress.value = progress
    if (progress.status === 'succeeded') {
      analysis.value = progress.analysis || null
      analysisLoading.value = false
      UiMessage.success('智能研判已完成')
      return
    }
    if (progress.status === 'failed') {
      analysis.value = progress.analysis || null
      analysisLoading.value = false
      notifyError(progress.error || '智能研判失败')
      return
    }
    analysisPollTimer = window.setTimeout(() => {
      void pollAnalysis(jobId, alarmId, viewToken)
    }, 800)
  } catch (error) {
    if (viewToken !== analysisViewToken || !detailVisible.value) return
    analysisLoading.value = false
    stopAnalysisPolling()
    notifyError(error)
  }
}

async function show(id) {
  if (opening.value === id) return
  opening.value = id
  try {
    await openDetail(id)
  } finally {
    if (opening.value === id) opening.value = ''
  }
}
async function openDetail(id) {
  const viewToken = ++analysisViewToken
  stopAnalysisPolling()
  analysisLoading.value = false
  analysisProgress.value = null
  try {
    const loaded = await api(`/api/v1/alarms/${encodeURIComponent(id)}`)
    if (viewToken !== analysisViewToken) return
    detail.value = loaded
    analysis.value = null
    detailTab.value = 'overview'
    detailVisible.value = true
    if (!can('menu:ai')) return
    const [savedResult, progressResult] = await Promise.allSettled([
      api(`/api/v1/ai/alarm-analysis/${encodeURIComponent(id)}`),
      api(`/api/v1/ai/alarm-analysis/${encodeURIComponent(id)}/progress`)
    ])
    if (viewToken !== analysisViewToken || !detailVisible.value) return
    analysis.value = savedResult.status === 'fulfilled' ? savedResult.value : null
    if (progressResult.status !== 'fulfilled') return
    analysisProgress.value = progressResult.value
    if (progressResult.value.status === 'running') {
      analysisLoading.value = true
      void pollAnalysis(progressResult.value.jobId, id, viewToken)
    } else if (progressResult.value.status === 'succeeded') {
      analysis.value = progressResult.value.analysis || analysis.value
      analysisLoading.value = false
    } else {
      analysisLoading.value = false
    }
  } catch (e) {
    if (viewToken === analysisViewToken) notifyError(e)
  }
}

async function refreshMediaDetail() {
  const alarmId = detail.value?.alarmId,
    viewToken = analysisViewToken
  if (!alarmId || !detailVisible.value) return mediaRefresh.cancel()
  try {
    const loaded = await mediaRefresh.run(signal => api(`/api/v1/alarms/${encodeURIComponent(alarmId)}`, { signal }))
    if (viewToken === analysisViewToken && detailVisible.value && detail.value?.alarmId === alarmId) detail.value = loaded
  } catch {
    /* Attachment polling retains the last known detail; explicit reads report errors. */
  }
}

async function runAnalysis() {
  if (!detail.value || analysisLoading.value) return
  const viewToken = analysisViewToken
  stopAnalysisPolling()
  analysisLoading.value = true
  analysisProgress.value = { status: 'running', stage: 'submitting', message: '正在提交研判任务' }
  try {
    const job = await api(`/api/v1/ai/alarm-analysis/${encodeURIComponent(detail.value.alarmId)}/run`, { method: 'POST', body: '{}' })
    if (viewToken !== analysisViewToken || !detailVisible.value) return
    analysisProgress.value = job
    if (job.status === 'succeeded') {
      analysis.value = job.analysis || null
      analysisLoading.value = false
      UiMessage.success('智能研判已完成')
      return
    }
    await pollAnalysis(job.jobId, detail.value.alarmId, viewToken)
  } catch (e) {
    if (viewToken !== analysisViewToken || !detailVisible.value) return
    analysisLoading.value = false
    notifyError(e)
  }
}

async function action(id, value) {
  if (actionPending[id]) return
  const inDetail = detailVisible.value && detail.value?.alarmId === id
  const row = items.value.find(item => item.alarmId === id) || (inDetail ? detail.value : null)
  let target = inDetail ? detail.value : row
  if (value === 'CLOSED' && inDetail && dispositionPanel.value?.dirty?.()) {
    if (dispositionPanel.value.hasResult?.()) {
      const saved = await dispositionPanel.value.save?.()
      if (!saved) return
      target = detail.value || saved
    } else {
      UiMessage.warning('核实结论还未保存，请先选择并保存核实结论再关闭告警')
      return
    }
  }
  if (value === 'CLOSED' && target && !target.disposition && requiresVerification(target)) {
    UiMessage.warning('火警及紧急告警须先填写核实结论再关闭')
    if (!inDetail) await show(id)
    return
  }
  actionPending[id] = value
  try {
    const updated = await api(`/api/v1/alarms/${encodeURIComponent(id)}/actions`, {
      method: 'POST',
      body: JSON.stringify({ action: value })
    })
    if (row && updated?.status) row.status = updated.status
    if (inDetail && detail.value?.alarmId === id)
      detail.value = { ...detail.value, ...(updated?.alarmId ? updated : { status: updated?.status || value }) }
    UiMessage.success(value === 'CLOSED' ? '告警已关闭' : '告警已确认')
    await load()
  } catch (e) {
    notifyError(e)
  } finally {
    delete actionPending[id]
  }
}
function removeAlarm(row) {
  return confirmDelete({
    label: `${row.deviceName || row.deviceId} · ${alarmType(row.alarmType)}`,
    path: `/api/v1/alarms/${encodeURIComponent(row.alarmId)}`,
    onDeleted: load,
    warning: '告警记录和研判结果将一并清理；活动告警请先关闭。'
  })
}

// 告警变化后 300 毫秒内合并刷新；打开中的详情被其他人确认或关闭时同步状态，核实表单的未保存输入不受影响。
useRealtime(
  ['alarm', 'refresh'],
  events => {
    const refreshDetail = detailVisible.value && events.some(event => !event.data?.alarmId || event.data.alarmId === detail.value?.alarmId)
    void load()
    if (refreshDetail) void refreshMediaDetail()
  },
  { debounce: 300 }
)
onMounted(async () => {
  const navigation = alarmNavigation(takeNavigation())
  // 从设备等页面带入的设备优先于上次保存的筛选。
  if (navigation.deviceId) {
    filters.deviceId = navigation.deviceId
    page.value = 1
  }
  await Promise.all([load(), navigation.alarmId ? show(navigation.alarmId) : null])
})
onBeforeUnmount(() => {
  analysisViewToken += 1
  stopAnalysisPolling()
  releaseVisionThumbs()
})
const statusTone = value => tone(alarmStatusTones, value)
const isCritical = value => String(value || '').toUpperCase() === 'CRITICAL'
const filtered = computed(() => Boolean(filters.status || filters.level || filters.deviceId || filters.rootCauseCategory))
function resetFilters() {
  filters.status = ''
  filters.level = ''
  filters.deviceId = ''
  filters.rootCauseCategory = ''
  load(true)
}
const selectedAlarmIds = ref([])
const selectedAlarmIdSet = computed(() => new Set(selectedAlarmIds.value))
const offPageSelectedCount = computed(() => {
  const pageIds = new Set(items.value.map(row => row.alarmId))
  let count = 0
  for (const id of selectedAlarmIds.value) {
    if (!pageIds.has(id)) count++
  }
  return count
})
const batchFailures = ref([])
const batchBusy = ref(false)
const batchDialogVisible = ref(false)
const batchForm = reactive({ result: 'FALSE_ALARM', rootCauseCategory: '', rootCauseDetail: '', notes: '' })
const allPageSelected = computed(() => items.value.length > 0 && items.value.every(row => selectedAlarmIdSet.value.has(row.alarmId)))
function clearSelection() {
  selectedAlarmIds.value = []
  batchFailures.value = []
}
function toggleSelectAll(checked) {
  const next = new Set(selectedAlarmIds.value)
  for (const row of items.value) {
    if (checked) next.add(row.alarmId)
    else next.delete(row.alarmId)
  }
  selectedAlarmIds.value = [...next]
}
function toggleSelectRow(alarmId, checked) {
  const next = new Set(selectedAlarmIds.value)
  if (checked) next.add(alarmId)
  else next.delete(alarmId)
  selectedAlarmIds.value = [...next]
}
const evidenceView = computed(() =>
  (analysis.value?.evidence || []).map(ev => ({
    ...ev,
    trend: trendPoints(ev.data),
    rows: evidenceRows(ev.data)
  }))
)
const evidenceTitleByKey = computed(() => new Map((analysis.value?.evidence || []).map(ev => [ev.key, ev.title || ev.key])))
async function runBatchAction(action, disposition = null) {
  if (!selectedAlarmIds.value.length || batchBusy.value) return
  if (selectedAlarmIds.value.length > 100) return UiMessage.warning('请将选择范围缩小至 100 条以内')
  batchBusy.value = true
  try {
    const body = { alarmIds: selectedAlarmIds.value, action }
    if (disposition) body.disposition = disposition
    const res = await api('/api/v1/alarms/batch-actions', { method: 'POST', body: JSON.stringify(body) })
    const ok = res.succeeded?.length || 0
    const fail = res.failed?.length || 0
    if (fail > 0) {
      UiMessage.warning(`批量处置完成：成功 ${ok} 条，失败 ${fail} 条（${res.failed[0]?.error || '请检查核实要求或权限'}）`)
    } else {
      UiMessage.success(`已批量处理 ${ok} 条告警`)
    }
    batchFailures.value = res.failed || []
    selectedAlarmIds.value = batchFailures.value.map(f => f.alarmId)
    batchDialogVisible.value = false
    await load()
  } catch (e) {
    notifyError(e)
  } finally {
    batchBusy.value = false
  }
}
function submitBatchClose() {
  void runBatchAction('CLOSED', {
    result: batchForm.result,
    rootCauseCategory: batchForm.rootCauseCategory,
    rootCauseDetail: batchForm.rootCauseDetail,
    notes: batchForm.notes
  })
}
function rowActions(row) {
  const open = ['ACTIVE', 'ACKED'].includes(row.status)
  return [
    { key: 'detail', label: '查看详情', loading: opening.value === row.alarmId, onClick: () => show(row.alarmId) },
    {
      key: 'floorplan',
      label: '平面定位',
      permission: 'menu:floorplan',
      hidden: !row.location?.floorId,
      onClick: () => emit('navigate', 'floorplan', { floorId: row.location.floorId, pointId: row.location.pointId })
    },
    {
      key: 'ack',
      label: '确认告警',
      permission: 'POST /api/v1/alarms/:id/actions',
      hidden: !open || !canAcknowledgeAlarm(row.status),
      loading: actionPending[row.alarmId] === 'ACKED',
      disabled: Boolean(actionPending[row.alarmId]),
      onClick: () => action(row.alarmId, 'ACKED')
    },
    {
      key: 'close',
      label: '关闭告警',
      type: 'danger',
      permission: 'POST /api/v1/alarms/:id/actions',
      hidden: !open,
      loading: actionPending[row.alarmId] === 'CLOSED',
      disabled: Boolean(actionPending[row.alarmId]),
      onClick: () => action(row.alarmId, 'CLOSED')
    },
    { key: 'delete', label: '删除', type: 'danger', permission: 'DELETE /api/v1/alarms/:id', hidden: open, onClick: () => removeAlarm(row) }
  ]
}

const groupBySource = ref(false)
const levelWeight = { CRITICAL: 4, HIGH: 3, MEDIUM: 2, LOW: 1, INFO: 0 }
const alarmClusters = computed(() => {
  const clusters = []
  const WINDOW_MS = 10 * 60 * 1000
  for (const row of items.value) {
    const loc = row.location
    const scopeKey = loc?.floorId || loc?.buildingId || row.gatewayId || row.deviceId || 'unknown'
    const scopeLabel = loc
      ? [loc.unitName, loc.buildingName, loc.floorName].filter(Boolean).join(' · ') || scopeKey
      : row.deviceName || row.deviceId
    const key = `${scopeKey}|${row.alarmType || ''}`
    const ts = Number(row.lastTriggeredAt || 0)
    const match = clusters.find(c => c.key === key && Math.abs(c.latestAt - ts) <= WINDOW_MS)
    if (match) {
      match.items.push(row)
      match.latestAt = Math.max(match.latestAt, ts)
      match.earliestAt = Math.min(match.earliestAt, ts)
      if ((levelWeight[String(row.alarmLevel || '').toUpperCase()] || 0) > (levelWeight[match.topLevel] || 0)) {
        match.topLevel = String(row.alarmLevel || '').toUpperCase()
      }
    } else {
      clusters.push({
        key,
        id: `${key}|${row.alarmId}`,
        scopeLabel,
        alarmType: row.alarmType,
        topLevel: String(row.alarmLevel || 'INFO').toUpperCase(),
        latestAt: ts,
        earliestAt: ts,
        items: [row]
      })
    }
  }
  return clusters
})
function selectCluster(cluster) {
  const next = new Set(selectedAlarmIds.value)
  for (const row of cluster.items) next.add(row.alarmId)
  selectedAlarmIds.value = [...next]
}
</script>

<template>
  <section class="filter-panel" aria-label="告警筛选与操作">
    <div class="filter-panel__row alarms-filter-grid">
      <DeviceFilterSelect v-model="filters.deviceId" @change="load(true)" />
      <ui-select v-model="filters.status" clearable placeholder="全部状态" aria-label="告警状态" @change="load(true)"
        ><ui-option v-for="(text, key) in alarmStatuses" :key="key" :label="text" :value="key"
      /></ui-select>
      <ui-select v-model="filters.level" clearable placeholder="全部等级" aria-label="告警等级" @change="load(true)"
        ><ui-option v-for="(text, key) in alarmLevels" :key="key" :label="text" :value="key"
      /></ui-select>
      <ui-select v-model="filters.rootCauseCategory" clearable placeholder="全部根因" aria-label="真实根因分类" @change="load(true)"
        ><ui-option v-for="(text, key) in rootCauseCategories" :key="key" :label="text" :value="key"
      /></ui-select>
    </div>
    <div class="filter-panel__row filter-panel__row--divider">
      <div class="filter-panel__group">
        <ui-button :type="groupBySource ? 'primary' : 'default'" plain @click="groupBySource = !groupBySource">{{
          groupBySource ? '已按同源聚合' : '同源故障聚合'
        }}</ui-button>
        <ui-button v-if="filtered" size="small" @click="resetFilters">重置筛选</ui-button>
      </div>
      <div class="filter-panel__actions">
        <span v-permission="'GET /api/v1/alarms/reports/monthly'" class="monthly-report"
          ><ui-select v-model="reportMonth" class="monthly-report__select" aria-label="月报月份" placeholder="选择月份">
            <ui-option v-for="opt in reportMonthOptions" :key="opt.value" :label="opt.label" :value="opt.value" /> </ui-select
          ><ui-button :loading="reporting" :disabled="!reportMonth" @click="downloadMonthly"
            ><FileText />{{ reporting && transferProgress ? `正在下载 ${transferProgress}` : '下载月报' }}</ui-button
          ></span
        ><ui-button v-permission="'GET /api/v1/alarms/export'" :loading="exporting" @click="exportAlarms"
          ><Download />{{ exporting && transferProgress ? `正在导出 ${transferProgress}` : '导出近 30 天' }}</ui-button
        ><ui-button plain type="primary" @click="openComplianceDialog">合规 SLA 报表</ui-button
        ><ui-button v-if="can('menu:ai')" plain type="primary" @click="qualityVisible = true">AI 研判质量统计</ui-button
        ><ui-button @click="failuresVisible = true">失败通知</ui-button
        ><ui-button :loading="loading" @click="load()"><RefreshCw />刷新</ui-button>
      </div>
    </div>
  </section>
  <ui-dialog v-model="failuresVisible" class="failed-notifications-dialog" title="失败通知" width="min(860px, 94vw)">
    <FailedNotifications v-if="failuresVisible" />
  </ui-dialog>
  <ui-dialog v-model="qualityVisible" title="AI 研判质量统计" width="min(960px, 95vw)">
    <AiAnalysisQuality v-if="qualityVisible" />
    <template #footer><ui-button @click="qualityVisible = false">关闭</ui-button></template>
  </ui-dialog>
  <ui-dialog v-model="complianceVisible" title="消防接警 SLA 与合规运营报表" width="min(920px, 95vw)">
    <div class="compliance-toolbar">
      <ui-select v-model="complianceMonth" class="monthly-report__select" aria-label="合规报表月份" @change="loadComplianceReport">
        <ui-option v-for="opt in reportMonthOptions" :key="opt.value" :label="opt.label" :value="opt.value" />
      </ui-select>
      <div class="compliance-toolbar__actions">
        <ui-button size="small" @click="downloadCompliance('csv')"><Download />导出 CSV</ui-button>
        <ui-button size="small" type="primary" @click="downloadCompliance('pdf')"><FileText />导出合规 PDF</ui-button>
      </div>
    </div>
    <div v-loading="complianceLoading" class="compliance-body">
      <template v-if="complianceReport">
        <div class="alarm-stats">
          <div>
            <span>当月告警总数</span><strong>{{ complianceReport.totalAlarms }}</strong>
            <small>活动中 {{ complianceReport.activeAlarms }} 条</small>
          </div>
          <div>
            <span>3 分钟接警达标率</span><strong>{{ (Number(complianceReport.sla?.within3MinRate || 0) * 100).toFixed(1) }}%</strong>
            <small>{{ complianceReport.sla?.within3MinCount || 0 }} / {{ complianceReport.totalAlarms }} 条</small>
          </div>
          <div>
            <span>5 分钟接警达标率</span><strong>{{ (Number(complianceReport.sla?.within5MinRate || 0) * 100).toFixed(1) }}%</strong>
            <small>平均确认 {{ formatDuration(complianceReport.sla?.avgAckMs) }}</small>
          </div>
          <div>
            <span>隐患整改闭环率</span><strong>{{ (Number(complianceReport.hazards?.closureRate || 0) * 100).toFixed(1) }}%</strong>
            <small>已消除 {{ complianceReport.hazards?.resolved || 0 }} / {{ complianceReport.hazards?.total || 0 }} 项</small>
          </div>
        </div>
        <div class="compliance-grid">
          <div class="compliance-panel">
            <strong>各单位设备在线率排行</strong>
            <ui-empty v-if="!complianceReport.unitOnlineRanks?.length" description="暂无设备在线统计" :image-size="44" />
            <ul v-else class="compliance-list">
              <li v-for="u in complianceReport.unitOnlineRanks" :key="u.unitId">
                <span>{{ u.unitName }}</span>
                <small>在线 {{ u.onlineCount }}/{{ u.totalDevices }}（{{ (u.onlineRate * 100).toFixed(1) }}%） · 告警 {{ u.alarmCount }}</small>
              </li>
            </ul>
          </div>
          <div class="compliance-panel">
            <strong>高频误报点位（Top 10）</strong>
            <ui-empty v-if="!complianceReport.topFalseAlarmDevices?.length" description="当月无已核实误报点位" :image-size="44" />
            <ul v-else class="compliance-list">
              <li v-for="d in complianceReport.topFalseAlarmDevices" :key="d.deviceId">
                <span>{{ d.deviceName || d.deviceId }}</span>
                <small>误报 {{ d.falseAlarms }} 次 / 共 {{ d.alarms }} 次</small>
              </li>
            </ul>
          </div>
        </div>
      </template>
    </div>
    <template #footer><ui-button @click="complianceVisible = false">关闭</ui-button></template>
  </ui-dialog>
  <div v-if="statistics" class="alarm-stats" aria-label="近 30 天核实统计">
    <div>
      <span>近 30 天告警</span><strong>{{ statistics.total }}</strong>
    </div>
    <div>
      <span>待核实火警</span><strong :class="{ danger: statistics.unverified > 0 }">{{ statistics.unverified }}</strong>
    </div>
    <div>
      <span>误报率</span><strong>{{ statistics.verified ? (statistics.falseAlarmRate * 100).toFixed(1) + '%' : '—' }}</strong
      ><small>已核实 {{ statistics.verified }} 条</small>
    </div>
    <div>
      <span>平均确认用时</span><strong>{{ formatDuration(statistics.acknowledge?.avgMs) }}</strong
      ><small v-if="statistics.acknowledge?.count">90% 在 {{ formatDuration(statistics.acknowledge.p90Ms) }} 内</small>
    </div>
    <div>
      <span>平均核实用时</span><strong>{{ formatDuration(statistics.verify?.avgMs) }}</strong
      ><small v-if="statistics.topFalseAlarmDevices?.length"
        >误报最多：{{ statistics.topFalseAlarmDevices[0].deviceName || statistics.topFalseAlarmDevices[0].deviceId }}</small
      >
    </div>
  </div>
  <div v-else-if="statisticsError" class="alarm-stats alarm-stats-error" role="alert">
    <span>近 30 天核实统计读取失败</span><ui-button size="small" plain @click="loadStatistics">重试</ui-button>
  </div>

  <div
    v-if="selectedAlarmIds.length"
    v-permission="'POST /api/v1/alarms/batch-actions'"
    class="alarm-batch-bar"
    role="region"
    aria-label="告警批量处置"
  >
    <span
      >已选 <strong>{{ selectedAlarmIds.length }}</strong> 条告警（含其他页或筛选前选择
      {{ offPageSelectedCount }} 条）</span
    >
    <details v-if="batchFailures.length">
      <summary>失败明细 · 已保留失败项，可重新操作</summary>
      <p v-for="f in batchFailures" :key="f.alarmId">{{ f.alarmId }} · {{ f.error }}</p>
    </details>
    <div class="alarm-batch-actions">
      <ui-button size="small" :loading="batchBusy" @click="runBatchAction('ACKED')">批量确认</ui-button>
      <ui-button size="small" type="primary" :loading="batchBusy" @click="batchDialogVisible = true">批量核实并关闭</ui-button>
      <ui-button size="small" @click="clearSelection">清空选择</ui-button>
    </div>
  </div>

  <DataTableCard
    :title="`告警 · ${total} 条`"
    :error="loadError"
    @retry="load()"
    :page="page"
    :page-size="pageSize"
    :total="total"
    @update:page="changePage"
    @update:page-size="changePageSize"
  >
    <div v-if="groupBySource" class="alarm-clusters" aria-label="同源故障聚合列表">
      <div v-if="!alarmClusters.length" class="muted-text">{{ filtered ? '没有符合筛选条件的告警' : '暂无告警' }}</div>
      <details v-for="cluster in alarmClusters" :key="cluster.id" class="alarm-cluster" :open="cluster.items.length > 1">
        <summary class="alarm-cluster-head">
          <ui-tag :type="tagType(cluster.topLevel)" :class="{ 'tag-critical': isCritical(cluster.topLevel) }" size="small" round>{{
            label(alarmLevels, cluster.topLevel, '未设置')
          }}</ui-tag>
          <b>{{ cluster.scopeLabel }}</b>
          <span>{{ alarmType(cluster.alarmType) }}</span>
          <ui-tag size="small">{{ cluster.items.length }} 条关联告警</ui-tag>
          <small class="subline">{{ formatTime(cluster.latestAt) }}</small>
          <ui-button
            v-if="cluster.items.length > 1"
            v-permission="'POST /api/v1/alarms/batch-actions'"
            size="small"
            text
            @click.prevent="selectCluster(cluster)"
            >全选本组</ui-button
          >
        </summary>
        <div class="alarm-cluster-body">
          <div v-for="row in cluster.items" :key="row.alarmId" class="alarm-cluster-row" @click="show(row.alarmId)">
            <span><b>{{ row.deviceName || row.deviceId }}</b>{{ row.componentName ? ` · ${row.componentName}` : '' }}</span>
            <span class="subline">{{ row.content || alarmType(row.alarmType) }}</span>
            <ui-tag :type="tagType(row.status)" size="small">{{ label(alarmStatuses, row.status, row.status) }}</ui-tag>
            <small class="subline">{{ formatTime(row.lastTriggeredAt) }}</small>
          </div>
        </div>
      </details>
    </div>

    <div v-else class="only-desktop">
      <ui-table v-loading="loading" :data="items" :empty-text="filtered ? '没有符合筛选条件的告警' : '暂无告警'">
        <ui-table-column width="46" align="center">
          <template #header>
            <ui-checkbox :model-value="allPageSelected" aria-label="全选当前页告警" @update:model-value="toggleSelectAll" />
          </template>
          <template #default="{ row }">
            <ui-checkbox
              :model-value="selectedAlarmIdSet.has(row.alarmId)"
              :aria-label="`选择告警 ${row.deviceName || row.deviceId}`"
              @update:model-value="checked => toggleSelectRow(row.alarmId, checked)"
            />
          </template>
        </ui-table-column>
        <ui-table-column label="时间" min-width="170"
          ><template #default="{ row }">{{ formatTime(row.lastTriggeredAt) }}</template></ui-table-column
        >
        <ui-table-column label="设备 / 来源" min-width="190"
          ><template #default="{ row }"
            ><b>{{ row.deviceName || row.deviceId }}</b
            ><small v-if="row.componentId" class="subline"
              >{{ row.componentName || row.componentId }} · {{ row.componentLocation || row.componentId }}</small
            ><small v-if="row.location" class="subline">{{
              [row.location.unitName, row.location.buildingName, row.location.floorName, row.location.pointName].filter(Boolean).join(' · ')
            }}</small
            ><small class="subline">{{ label(alarmSources, row.source, '其他来源') }}</small></template
          ></ui-table-column
        >
        <ui-table-column label="告警类型" min-width="150"
          ><template #default="{ row }">{{ alarmType(row.alarmType) }}</template></ui-table-column
        >
        <ui-table-column label="等级" width="90"
          ><template #default="{ row }"
            ><ui-tag :type="tagType(row.alarmLevel)" :class="{ 'tag-critical': isCritical(row.alarmLevel) }" round>{{
              label(alarmLevels, row.alarmLevel, '未设置')
            }}</ui-tag></template
          ></ui-table-column
        >
        <ui-table-column label="状态" width="100"
          ><template #default="{ row }"><StatusDot :tone="statusTone(row.status)" :label="label(alarmStatuses, row.status)" /></template
        ></ui-table-column>
        <ui-table-column label="核实结论" width="110"
          ><template #default="{ row }"
            ><span v-if="row.disposition">{{ label(dispositionResults, row.disposition.result) }}</span
            ><span v-else-if="requiresVerification(row)" class="pending-verify">待核实</span><span v-else class="subline">—</span></template
          ></ui-table-column
        >
        <ui-table-column label="操作" fixed="right" width="260" align="right"
          ><template #default="{ row }"><RowActions :actions="rowActions(row)" /></template
        ></ui-table-column>
      </ui-table>
    </div>
    <ul class="alarm-cards only-mobile" :class="{ 'ui-loading': loading }">
      <li v-for="row in items" :key="row.alarmId" class="alarm-card">
        <button type="button" class="alarm-card__title" @click="show(row.alarmId)">
          <strong>{{ row.deviceName || row.deviceId }}</strong
          ><small>{{ alarmType(row.alarmType) }} · {{ formatTime(row.lastTriggeredAt) }}</small>
        </button>
        <div class="alarm-card__meta">
          <ui-tag :type="tagType(row.alarmLevel)" :class="{ 'tag-critical': isCritical(row.alarmLevel) }" round size="small">{{
            label(alarmLevels, row.alarmLevel, '未设置')
          }}</ui-tag>
          <StatusDot :tone="statusTone(row.status)" :label="label(alarmStatuses, row.status)" />
          <span v-if="row.disposition">{{ label(dispositionResults, row.disposition.result) }}</span
          ><span v-else-if="requiresVerification(row)" class="pending-verify">待核实</span>
        </div>
        <RowActions :actions="rowActions(row)" />
      </li>
      <li v-if="!items.length && !loading" class="alarm-cards__empty">{{ filtered ? '没有符合筛选条件的告警' : '暂无告警' }}</li>
    </ul>
  </DataTableCard>

  <ui-dialog
    :model-value="detailVisible"
    class="alarm-detail-dialog"
    title="告警详情"
    width="min(780px, 94vw)"
    @update:model-value="setDetailVisible"
    @closed="handleDetailClosed"
  >
    <ui-tabs v-if="detail" v-model="detailTab" class="alarm-detail-tabs">
      <ui-tab-pane name="overview" label="概览与处置" display-directive="show">
        <ui-descriptions :column="1" border>
          <ui-descriptions-item label="告警内容">{{ detail.content || '—' }}</ui-descriptions-item>
          <ui-descriptions-item label="告警编号">{{ detail.alarmId }}</ui-descriptions-item
          ><ui-descriptions-item label="设备">{{ detail.deviceName || detail.deviceId }}</ui-descriptions-item
          ><ui-descriptions-item v-if="detail.componentId" label="部件"
            >{{ detail.componentName || detail.componentId }}（{{ detail.componentId }}）</ui-descriptions-item
          ><ui-descriptions-item v-if="detail.componentLocation" label="部件位置">{{ detail.componentLocation }}</ui-descriptions-item
          ><ui-descriptions-item label="告警类型">{{ alarmType(detail.alarmType) }}</ui-descriptions-item
          ><ui-descriptions-item label="等级 / 状态"
            ><ui-tag :type="tagType(detail.alarmLevel)" :class="{ 'tag-critical': isCritical(detail.alarmLevel) }">{{
              label(alarmLevels, detail.alarmLevel)
            }}</ui-tag>
            {{ label(alarmStatuses, detail.status) }}</ui-descriptions-item
          ><ui-descriptions-item label="来源">{{ label(alarmSources, detail.source, '其他来源') }}</ui-descriptions-item
          ><ui-descriptions-item label="首次发生">{{ formatTime(detail.firstTriggeredAt) }}</ui-descriptions-item
          ><ui-descriptions-item label="最后发生">{{ formatTime(detail.lastTriggeredAt) }}</ui-descriptions-item
          ><ui-descriptions-item label="触发次数">{{ detail.triggerCount }}</ui-descriptions-item>
        </ui-descriptions>
        <AlarmDisposition v-if="detailVisible && detail" ref="dispositionPanel" :alarm="detail" @updated="dispositionUpdated" />
        <details class="raw-detail top-gap">
          <summary>查看原始数据</summary>
          <pre>{{ pretty(detail) }}</pre>
        </details>
      </ui-tab-pane>

      <ui-tab-pane v-if="can('menu:ai')" name="ai" label="云端 AI 归因">
        <ui-card shadow="never">
          <template #header
            ><div class="card-header">
              <strong>智能研判</strong
              ><ui-button
                v-permission="'POST /api/v1/ai/alarm-analysis/:alarmId/run'"
                size="small"
                type="primary"
                :loading="analysisLoading"
                :disabled="analysisLoading"
                @click="runAnalysis"
                >{{ analysisLoading ? '研判中…' : analysis ? '重新研判' : '开始研判' }}</ui-button
              >
            </div></template
          >
          <div v-if="analysisProgress" class="analysis-progress" aria-live="polite">
            <div class="analysis-progress-heading">
              <strong>{{ analysisProgress.message || '智能正在处理' }}</strong
              ><span v-if="hasProgress">{{ progressPercent }}%</span>
            </div>
            <ui-progress v-if="hasProgress" :percentage="progressPercent" :status="progressStatus" :stroke-width="10" />
            <small v-if="analysisProgress.status === 'running'">{{ formatRemaining(analysisProgress.estimatedRemainingMs) }}</small>
            <small v-else>{{ analysisProgress.status === 'succeeded' ? '处理完成' : analysisProgress.error || '处理失败' }}</small>
          </div>
          <ui-empty v-if="!analysis && !analysisLoading" description="该告警尚未研判，点击“开始研判”后执行" :image-size="52" />
          <div v-if="analysis" class="analysis-grid">
            <div v-if="visionEvidenceImages.length" class="vision-review-banner">
              <div class="vision-review-banner__head">
                <ui-tag size="small" type="primary" round>已结合现场抓拍图复核（{{ visionEvidenceImages.length }} 张）</ui-tag>
                <small class="subline">云端多模态辅助核实结果仅供参考，最终以人工现场确认为准</small>
              </div>
              <div v-if="visionThumbs.length" class="vision-thumbs">
                <figure v-for="thumb in visionThumbs" :key="thumb.id" class="vision-thumb">
                  <img :src="thumb.url" :alt="thumb.name" />
                  <figcaption>{{ thumb.name }}</figcaption>
                </figure>
              </div>
            </div>
            <ui-alert :title="analysis.summary || '智能未返回摘要'" :type="riskAlertType(analysis.riskLevel)" :closable="false" show-icon />
            <div>
              <strong>风险等级：</strong>{{ alarmLevel(analysis.riskLevel) }}
              <span class="subline">置信度 {{ analysis.confidence == null ? '—' : Number(analysis.confidence).toFixed(2) }}</span>
            </div>
            <div v-if="analysis.causes?.length">
              <strong>可能原因 · 按置信度排序</strong>
              <ol>
                <li v-for="(cause, index) in analysis.causes" :key="index">
                  {{ cause.reason }}（{{ Math.round(cause.confidence * 100) }}%）
                  <ui-button v-for="key in cause.evidenceKeys" :key="key" size="small" plain type="primary" @click="showEvidence(key)">
                    {{ evidenceTitleByKey.get(key) || key }}
                  </ui-button>
                </li>
              </ol>
            </div>
            <div v-else-if="analysis.possibleReasons?.length">
              <strong>可能原因</strong>
              <ul>
                <li v-for="item in analysis.possibleReasons" :key="item">{{ item }}</li>
              </ul>
            </div>
            <div v-if="analysis.suspectedFalseAlarm != null || analysis.uncertainty || analysis.falseAlarmBasis">
              <strong>{{
                analysis.suspectedFalseAlarm == null ? '误报证据不足' : analysis.suspectedFalseAlarm ? '疑似误报，仍须现场核实' : '未判为误报'
              }}</strong>
              <p>{{ analysis.falseAlarmBasis }}</p>
              <small v-if="analysis.uncertainty">待核实 · {{ analysis.uncertainty }}</small>
            </div>
            <div v-if="analysis.providers?.length">
              <small v-for="p in analysis.providers" :key="p.id" class="subline"
                >{{ p.name }} · {{ p.error || (p.status === 'ok' ? '已采集' : '暂无证据') }}
              </small>
            </div>
            <div v-if="analysis.suggestions?.length">
              <strong>建议处置</strong>
              <ul>
                <li v-for="item in analysis.suggestions" :key="item">{{ item }}</li>
              </ul>
            </div>
            <div v-if="evidenceView.length" class="evidence-section">
              <strong>归因证据（{{ evidenceView.length }} 项）</strong>
              <details :id="'analysis-evidence-' + ev.key" v-for="ev in evidenceView" :key="ev.key" class="evidence-item">
                <summary>{{ ev.title || ev.key }}</summary>
                <svg
                  v-if="ev.trend"
                  viewBox="0 0 320 80"
                  width="100%"
                  height="96"
                  role="img"
                  aria-label="按时间先后排列的测点采样趋势"
                >
                  <polyline :points="ev.trend" fill="none" stroke="currentColor" stroke-width="2" />
                </svg>
                <table class="evidence-table">
                  <tbody>
                    <tr v-for="(row, i) in ev.rows" :key="i">
                      <th>{{ row.label }}</th>
                      <td>{{ row.display }}</td>
                    </tr>
                  </tbody>
                </table>
              </details>
            </div>
            <small class="subline">{{ analysisKnowledgeText(analysis) }}</small
            ><small class="subline">模型：{{ analysis.model || '—' }} · 生成时间：{{ formatTime(analysis.createdAt) }}</small>
          </div>
        </ui-card>
      </ui-tab-pane>

      <ui-tab-pane name="location" label="定位、视频与附件">
        <AlarmLocation
          v-if="detailVisible && detail && can('menu:sites')"
          :alarm="detail"
          @navigate="
            (page, target) => {
              setDetailVisible(false)
              emit('navigate', page, target)
            }
          "
        />
        <AlarmLinkedCameras
          v-if="detailVisible && detail && permissionState.menuEnabled('cameras')"
          :alarm="detail"
          :compact="isMobile"
          @snapshot-saved="dispositionUpdated"
        />
        <AlarmAttachments v-if="detailVisible && detail" :alarm="detail" @updated="dispositionUpdated" />
      </ui-tab-pane>

      <ui-tab-pane v-if="can('menu:notifications')" name="notifications" label="通知记录">
        <AlarmNotifications v-if="detailVisible && detail" :alarm-id="detail.alarmId" />
      </ui-tab-pane>
    </ui-tabs>
    <template #footer
      ><ui-button @click="setDetailVisible(false)">关闭详情</ui-button
      ><ui-button
        v-if="detailOpen && canAcknowledgeAlarm(detail.status)"
        v-permission="'POST /api/v1/alarms/:id/actions'"
        type="primary"
        :loading="actionPending[detail.alarmId] === 'ACKED'"
        :disabled="Boolean(actionPending[detail.alarmId])"
        @click="action(detail.alarmId, 'ACKED')"
        >确认告警</ui-button
      ><ui-button
        v-if="detailOpen"
        v-permission="'POST /api/v1/alarms/:id/actions'"
        plain
        type="danger"
        :loading="actionPending[detail.alarmId] === 'CLOSED'"
        :disabled="Boolean(actionPending[detail.alarmId])"
        @click="action(detail.alarmId, 'CLOSED')"
        >关闭告警</ui-button
      ></template
    >
  </ui-dialog>
  <ui-dialog v-model="batchDialogVisible" title="批量核实并关闭告警" width="min(520px, 94vw)">
    <ui-form label-position="top">
      <ui-form-item label="核实结论" required>
        <ui-select v-model="batchForm.result">
          <ui-option v-for="(text, code) in dispositionResults" :key="code" :value="code" :label="text" />
        </ui-select>
      </ui-form-item>
      <ui-form-item label="真实根因分类（沉淀供 AI 复盘复用）">
        <ui-select v-model="batchForm.rootCauseCategory" clearable placeholder="请选择真实根因">
          <ui-option v-for="(text, code) in rootCauseCategories" :key="code" :value="code" :label="text" />
        </ui-select>
      </ui-form-item>
      <ui-form-item label="真实根因详情（可选）">
        <ui-input v-model="batchForm.rootCauseDetail" maxlength="500" placeholder="例如：三楼施工扬尘引发同层多点烟感误报" />
      </ui-form-item>
      <ui-form-item label="处置说明">
        <ui-input v-model="batchForm.notes" type="textarea" :rows="3" maxlength="1000" placeholder="现场核实与处置结果说明" />
      </ui-form-item>
    </ui-form>
    <template #footer>
      <ui-button :disabled="batchBusy" @click="batchDialogVisible = false">取消</ui-button>
      <ui-button type="primary" :loading="batchBusy" @click="submitBatchClose">确认关闭（{{ selectedAlarmIds.length }} 条）</ui-button>
    </template>
  </ui-dialog>
</template>

<style scoped>
.alarms-filter-grid {
  display: grid;
  grid-template-columns: minmax(200px, 1.4fr) repeat(3, minmax(130px, 1fr));
  gap: var(--space-2);
}
.alarms-filter-grid > * {
  width: 100%;
  min-width: 0;
}
@media (max-width: 900px) {
  .alarms-filter-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
@media (max-width: 480px) {
  .alarms-filter-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
.alarm-cards {
  position: relative;
  margin: 0;
  padding: 0;
  list-style: none;
}
.alarm-card {
  display: grid;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--border);
}
.alarm-card:last-child {
  border-bottom: 0;
}
.alarm-card__title {
  display: grid;
  gap: 2px;
  padding: 0;
  color: var(--text-strong);
  background: none;
  border: 0;
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.alarm-card__title small {
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}
.alarm-card__title:hover strong {
  color: var(--primary-text);
  text-decoration: underline;
}
.alarm-card__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-3);
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
}
.alarm-card :deep(.row-actions) {
  justify-content: flex-start;
}
.alarm-cards__empty {
  padding: var(--space-8) var(--space-4);
  color: var(--text-muted);
  text-align: center;
}
.raw-detail summary {
  color: var(--text-secondary);
  cursor: pointer;
}
.monthly-report {
  display: inline-flex;
  gap: var(--space-2);
  align-items: center;
}
.monthly-report__select {
  width: 142px;
}
.alarm-stats {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: var(--space-3);
  margin-bottom: var(--space-3);
}
.alarm-stats-error {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3);
  color: var(--danger-text, var(--danger));
  background: var(--surface);
  border: 1px solid var(--danger-border);
  border-radius: var(--radius-lg);
}
.alarm-stats > div {
  display: grid;
  gap: 2px;
  padding: var(--space-3);
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
}
.alarm-stats span,
.alarm-stats small {
  color: var(--text-muted);
  font-size: 12px;
}
.alarm-stats strong {
  font-size: 20px;
  color: var(--text-strong);
}
.alarm-stats strong.danger,
.pending-verify {
  color: var(--danger);
}
@media (max-width: 480px) {
  .alarm-stats > div:last-child:nth-child(odd) {
    grid-column: 1 / -1;
  }
}
.analysis-grid {
  display: grid;
  gap: 9px;
  line-height: 1.65;
}
.analysis-grid :deep(ul) {
  margin: 5px 0 0;
  padding-left: 20px;
  color: var(--text);
}
.analysis-progress {
  margin: 12px 0;
  padding: 12px;
  background: var(--surface-inset);
  border: 1px solid var(--info-border);
  border-radius: 5px;
}
.analysis-progress-heading {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 7px;
  color: var(--primary-text);
  font-size: 13px;
}
.analysis-progress-heading span {
  color: var(--primary-text);
  font-weight: 700;
}
.analysis-progress small {
  display: block;
  margin-top: 7px;
  color: var(--text-secondary);
  font-size: 12px;
}
.evidence-table {
  width: 100%;
  table-layout: fixed;
  text-align: left;
  overflow-wrap: anywhere;
}
.evidence-table th,
.evidence-table td {
  padding: 5px 8px;
  border-bottom: 1px solid var(--border);
  font-weight: 400;
}
.alarm-batch-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 14px;
  margin-bottom: 12px;
  border: 1px solid var(--primary-border);
  border-radius: var(--radius-md);
  background: var(--primary-soft);
}
.alarm-batch-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
.alarm-clusters {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.alarm-cluster {
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface);
}
.alarm-cluster-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  cursor: pointer;
}
.alarm-cluster-body {
  border-top: 1px solid var(--border);
  padding: 6px 12px;
}
.alarm-cluster-row {
  display: grid;
  grid-template-columns: minmax(140px, 1fr) minmax(160px, 2fr) auto auto;
  align-items: center;
  gap: 10px;
  padding: 7px 4px;
  border-bottom: 1px solid var(--border);
  cursor: pointer;
}
.alarm-cluster-row:last-child {
  border-bottom: none;
}
.compliance-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 10px;
  margin-bottom: 12px;
}
.compliance-toolbar__actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
.compliance-body {
  min-height: 160px;
}
.compliance-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
  gap: 12px;
  margin-top: 12px;
}
.compliance-panel {
  padding: 12px;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface-inset);
}
.compliance-panel > strong {
  display: block;
  margin-bottom: 8px;
  color: var(--text-strong);
}
.compliance-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 6px;
}
.compliance-list li {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--font-size-xs);
  padding-bottom: 6px;
  border-bottom: 1px dashed var(--border);
}
.compliance-list li:last-child {
  border-bottom: 0;
  padding-bottom: 0;
}
.compliance-list small {
  color: var(--text-muted);
}
.vision-review-banner {
  display: grid;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--primary-border);
  border-radius: var(--radius-md);
  background: var(--primary-soft);
}
.vision-review-banner__head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.vision-thumbs {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
}
.vision-thumb {
  margin: 0;
  width: 140px;
  display: grid;
  gap: 4px;
}
.vision-thumb img {
  width: 140px;
  height: 88px;
  object-fit: cover;
  border-radius: var(--radius-sm);
  border: 1px solid var(--border);
  background: var(--surface);
}
.vision-thumb figcaption {
  font-size: 11px;
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
@media (max-width: 767px) {
  .monthly-report {
    width: 100%;
    flex-wrap: wrap;
  }
  .monthly-report__select {
    flex: 1 1 140px;
  }
  .alarm-batch-bar {
    flex-direction: column;
    align-items: stretch;
  }
  .alarm-cluster-row {
    grid-template-columns: minmax(0, 1fr) auto;
  }
  :deep(.alarm-detail-dialog .ui-dialog) {
    width: 100vw !important;
    max-width: 100vw;
    margin: 0;
    border-radius: 0;
    min-height: 100dvh;
    display: flex;
    flex-direction: column;
  }
  :deep(.alarm-detail-dialog .ui-dialog__body) {
    flex: 1 1 auto;
    overflow-y: auto;
    padding-bottom: 16px;
  }
  :deep(.alarm-detail-dialog .ui-dialog__footer) {
    position: sticky;
    bottom: 0;
    z-index: 5;
    background: var(--surface);
    border-top: 1px solid var(--border);
    display: flex;
    gap: 8px;
  }
  :deep(.alarm-detail-dialog .ui-dialog__footer > *) {
    flex: 1 1 0;
  }
}
</style>
