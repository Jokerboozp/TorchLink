<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import {
  Activity,
  AlertTriangle,
  ArrowLeft,
  BellRing,
  Building2,
  Check,
  ClipboardCheck,
  Cpu,
  Flame,
  Gauge,
  Maximize2,
  Minimize2,
  Play,
  Pause,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
  Video,
  Volume2,
  VolumeX,
  Wrench,
  X
} from '@lucide/vue'
import { api, apiBlob, formatTime, isAbort, notifyError, session } from '../api'
import { compactCount } from '../dashboard.js'
import { playAlarmTone, unlockAlarmAudio } from '../globalAlert'
import { alarmLevel, alarmType, dispositionResults, rootCauseCategories } from '../labels'
import { can, permissionState } from '../permissions'
import { realtimeStatus, retryRealtime } from '../realtime'
import { UiMessage } from '../ui/feedback.js'
import { useListLoader } from '../composables/useListLoader'
import { useRealtime } from '../composables/useRealtime'
import {
  alarmElapsedMs,
  alarmHeadline,
  alarmLocationText,
  formatElapsedMs,
  formatSlaDuration,
  loadWallboardPrefs,
  normalizeRiskBadge,
  saveWallboardPrefs,
  sortWallboardAlarms,
  wallboardDeviceRings,
  wallboardOnlineStats,
  wallboardProductRows,
  wallboardRootCauseRows,
  wallboardTopAlarmTypes
} from '../wallboard.js'
import WallboardAlarmQueue from '../components/wallboard/WallboardAlarmQueue.vue'
import WallboardCenterStage from '../components/wallboard/WallboardCenterStage.vue'
import WallboardTrendChart from '../components/wallboard/WallboardTrendChart.vue'

const emit = defineEmits(['navigate'])

const prefIdentity = () => ({ tenant: session.tenant, user: session.user })
const initialPrefs = loadWallboardPrefs(typeof localStorage !== 'undefined' ? localStorage : null, prefIdentity())

const isFullscreen = ref(false)
const autoPopup = ref(initialPrefs.autoPopup)
const soundEnabled = ref(initialPrefs.soundEnabled)
const autoCycle = ref(initialPrefs.autoCycle)
const blueprintMode = ref(initialPrefs.blueprintMode)
const trendDays = ref(7)
const centerMode = ref('floorplan') // 'floorplan' | 'video' | 'overview'
const leftBottomTab = ref('units') // 'units' | 'products'
const rightStatTab = ref('rootCause') // 'rootCause' | 'falseAlarm' | 'alarmTypes'
const selectedUnitId = ref('')
const hoveredStateKey = ref('')

// High-precision wallboard clock & 1-second tick for live SLA timers
const nowMs = ref(Date.now())
const timeClock = ref('')
const dateClock = ref('')
let clockTimer = 0
let cycleTimer = 0

// Core datasets
const loading = ref(false)
const loadError = ref('')
const lastSyncAt = ref(0)
const dashboard = ref(null)
const rawAlarms = ref([])
const compliance = ref(null)
const topHazards = ref([])
const sites = ref({ units: [], buildings: [], floors: [] })
const allCameras = ref([])
const mediaConfigured = ref(true)

// Focus & floor state
const focusAlarmId = ref('')
const selectedFloorId = ref('')
const floorMonitor = ref(null)
const floorPlanUrl = ref('')
const floorLoading = ref(false)
const floorCameras = ref([])
const ackingId = ref('')

// Focus alarm telemetry & Cloud AI analysis
const focusTelemetry = ref(null)
const focusTelemetryLoading = ref(false)
const focusAnalysis = ref(null)
const focusAnalysisLoading = ref(false)
const focusAnalysisProgress = ref(null)

// Live realtime pulse log
const realtimeLog = ref([])
let logSeq = 1
let lastToneAt = 0
let knownAlarmIds = new Set()
let initializedAlarms = false
let disposed = false
let mainSeq = 0
let floorPlanKey = ''
let aiPollTimer = 0
let aiViewToken = 0

const floorLoader = useListLoader(floorLoading)
const planLoader = useListLoader()
const floorCamLoader = useListLoader()
const telemetryLoader = useListLoader(focusTelemetryLoading)

// Inline quick disposition modal state
const dispAlarm = ref(null)
const dispSaving = ref(false)
const dispError = ref('')
const dispForm = reactive({
  result: 'FALSE_ALARM',
  rootCauseCategory: '',
  rootCauseDetail: '',
  notes: '',
  closeAfterSave: false
})

// Capability & permission gates
const camerasEnabled = computed(() => permissionState.menuEnabled('cameras'))
const sitesEnabled = computed(() => permissionState.menuEnabled('sites') || permissionState.menuEnabled('floorplan'))
const aiEnabled = computed(() => can('menu:ai'))
const inspectionEnabled = computed(() => can('menu:inspection'))
const canAck = computed(() => can('POST /api/v1/alarms/:id/actions'))
const canDispose = computed(() => can('POST /api/v1/alarms/:id/disposition'))
const canRunAi = computed(() => aiEnabled.value && can('POST /api/v1/ai/alarm-analysis/:alarmId/run'))

// Unit selector options (union of configured units + compliance unit ranks)
const unitOptions = computed(() => {
  const map = new Map()
  for (const u of sites.value?.units || []) {
    map.set(u.id, { id: u.id, name: u.name })
  }
  for (const u of compliance.value?.unitOnlineRanks || []) {
    if (u.unitId && u.unitId !== '__unassigned__' && !map.has(u.unitId)) {
      map.set(u.unitId, { id: u.unitId, name: u.unitName })
    }
  }
  return [...map.values()]
})

// Alarms filtered by selected unit (when chosen) and sorted by priority
const activeAlarms = computed(() => {
  const list = selectedUnitId.value
    ? rawAlarms.value.filter(a => a.location?.unitId === selectedUnitId.value)
    : rawAlarms.value
  return sortWallboardAlarms(list)
})

const focusAlarm = computed(
  () => activeAlarms.value.find(a => a.alarmId === focusAlarmId.value) || activeAlarms.value[0] || null
)

const criticalAlarms = computed(() =>
  activeAlarms.value.filter(a => String(a.alarmLevel || '').toUpperCase() === 'CRITICAL')
)
const highUrgentAlarms = computed(() =>
  activeAlarms.value.filter(a => ['CRITICAL', 'HIGH'].includes(String(a.alarmLevel || '').toUpperCase()))
)
const unackedActiveCount = computed(() => {
  const local = activeAlarms.value.filter(a => String(a.status || '').toUpperCase() === 'ACTIVE').length
  if (!selectedUnitId.value && dashboard.value?.activeAlarms != null) {
    return Math.max(Number(dashboard.value.activeAlarms), local)
  }
  return local
})
const ackedOngoingCount = computed(() =>
  activeAlarms.value.filter(a => String(a.status || '').toUpperCase() === 'ACKED').length
)
const kpiActiveTotal = computed(() =>
  !selectedUnitId.value ? unackedActiveCount.value + ackedOngoingCount.value : activeAlarms.value.length
)
const kpiCriticalCount = computed(() => {
  if (!selectedUnitId.value && dashboard.value?.levels?.CRITICAL != null) {
    return Math.max(Number(dashboard.value.levels.CRITICAL), criticalAlarms.value.length)
  }
  return criticalAlarms.value.length
})
const kpiHighUrgentCount = computed(() => {
  if (!selectedUnitId.value && dashboard.value?.highAlarms != null) {
    return Math.max(Number(dashboard.value.highAlarms), highUrgentAlarms.value.length)
  }
  return highUrgentAlarms.value.length
})

const systemPosture = computed(() => {
  if (criticalAlarms.value.length > 0) return { key: 'critical', label: '紧急火警处置', short: '紧急火警' }
  if (activeAlarms.value.length > 0) return { key: 'warning', label: '预警值守中', short: '预警值守' }
  return { key: 'calm', label: '全域平稳值守', short: '运行平稳' }
})

// Top KPI & analytics derivations
const onlineStats = computed(() => wallboardOnlineStats(dashboard.value))
const deviceRings = computed(() => wallboardDeviceRings(dashboard.value?.states))
const visibleDeviceRings = computed(() => {
  const active = deviceRings.value.filter(seg => seg.count > 0)
  const gap = active.length > 1 ? 0.8 : 0
  return active.map(seg => {
    const len = Math.max(seg.percent - gap, 0.2)
    return { ...seg, dash: `${len} ${100 - len}` }
  })
})
const hoveredState = computed(() => deviceRings.value.find(seg => seg.key === hoveredStateKey.value) || null)

const connectionSummary = computed(() => {
  const conn = dashboard.value?.connections || {}
  const connected = Number(conn.CONNECTED || 0)
  const disconnected = Number(conn.DISCONNECTED || 0)
  const total = connected + disconnected + Number(conn.UNKNOWN || 0)
  return { connected, disconnected, total, rate: total > 0 ? Math.round((connected / total) * 100) : 0 }
})

const dataActivitySummary = computed(() => {
  const ds = dashboard.value?.dataStatuses || {}
  const active = Number(ds.ACTIVE || 0)
  const silent = Number(ds.SILENT || 0)
  const total = active + silent + Number(ds.UNKNOWN || 0)
  return { active, silent, total, rate: total > 0 ? Math.round((active / total) * 100) : 0 }
})

const productRows = computed(() => wallboardProductRows(dashboard.value?.products, 6))
const rootCauseRows = computed(() => wallboardRootCauseRows(compliance.value?.rootCauseCounts, 5))
const alarmTypeRows = computed(() => wallboardTopAlarmTypes(dashboard.value?.alarmTypes, 5))
const falseAlarmRows = computed(() => (compliance.value?.topFalseAlarmDevices || []).slice(0, 5))

const slaStats = computed(() => {
  const c = compliance.value
  const total = Number(c?.totalAlarms || 0)
  const hasData = Boolean(c && total > 0)
  const r3 = hasData ? Math.min(1, Math.max(0, Number(c.sla?.within3MinRate || 0))) : null
  const r5 = hasData ? Math.min(1, Math.max(0, Number(c.sla?.within5MinRate || 0))) : null
  const arcTotal = 188.5 // half circumference of r=60
  const tone =
    r3 == null ? '#38bdf8' : r3 >= 0.95 ? '#10b981' : r3 >= 0.85 ? '#38bdf8' : r3 >= 0.7 ? '#fbbf24' : '#ff4d5a'
  return {
    hasData,
    rate3: r3,
    rate3Text: r3 == null ? '—' : `${(r3 * 100).toFixed(1)}%`,
    rate5Text: r5 == null ? '—' : `${(r5 * 100).toFixed(1)}%`,
    avgAckText: formatSlaDuration(c?.sla?.avgAckMs),
    p90AckText: formatSlaDuration(c?.sla?.p90AckMs),
    falseRateText: c?.disposition?.verified ? `${(Number(c.disposition.falseAlarmRate || 0) * 100).toFixed(1)}%` : '—',
    verifiedCount: Number(c?.disposition?.verified || 0),
    arcDash: `${r3 == null ? 0 : (r3 * arcTotal).toFixed(1)} ${arcTotal}`,
    tone
  }
})

const hazardStats = computed(() => {
  const h = compliance.value?.hazards
  const total = Number(h?.total || 0)
  const resolved = Number(h?.resolved || 0)
  const pending = Number(h?.pending || 0)
  const processing = Number(h?.processing || 0)
  const rechecked = Number(h?.rechecked || 0)
  const rate = total > 0 ? Math.min(1, Number(h?.closureRate || resolved / total)) : null
  return {
    total,
    resolved,
    pending,
    processing,
    rechecked,
    unresolved: Math.max(0, total - resolved),
    rateText: rate == null ? '—' : `${Math.round(rate * 100)}%`,
    ratePercent: rate == null ? 0 : Math.round(rate * 100)
  }
})

const onlineCameraCount = computed(() => allCameras.value.filter(c => c.status === 'online').length)

const realtimeBadge = computed(() => {
  if (realtimeStatus.state === 'ok') return { tone: 'ok', text: '实时在线' }
  if (realtimeStatus.state === 'connecting') return { tone: 'warn', text: '建立连接' }
  if (realtimeStatus.state === 'retrying') return { tone: 'warn', text: '重连中' }
  return { tone: 'err', text: '通道中断' }
})

const hazardActionLabels = { pending: '待处理', processing: '处理中', rechecked: '已复查', resolved: '已消除' }

// Persist user wallboard preferences per tenant & user
watch([autoPopup, soundEnabled, autoCycle, blueprintMode], () => {
  saveWallboardPrefs(typeof localStorage !== 'undefined' ? localStorage : null, prefIdentity(), {
    autoPopup: autoPopup.value,
    soundEnabled: soundEnabled.value,
    autoCycle: autoCycle.value,
    blueprintMode: blueprintMode.value
  })
})

function updateClock() {
  const now = new Date()
  nowMs.value = now.getTime()
  const pad = n => String(n).padStart(2, '0')
  const week = ['日', '一', '二', '三', '四', '五', '六'][now.getDay()]
  timeClock.value = `${pad(now.getHours())}:${pad(now.getMinutes())}:${pad(now.getSeconds())}`
  dateClock.value = `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())} 周${week}`
}

function pushRealtimeLog(text, tone = 'info') {
  const now = new Date()
  const pad = n => String(n).padStart(2, '0')
  const time = `${pad(now.getHours())}:${pad(now.getMinutes())}:${pad(now.getSeconds())}`
  realtimeLog.value = [{ id: logSeq++, text, tone, time }, ...realtimeLog.value].slice(0, 20)
}

async function triggerAlertSound(force = false) {
  if (!force && !soundEnabled.value) return
  if (!force && Date.now() - lastToneAt < 3000) return
  lastToneAt = Date.now()
  const played = await playAlarmTone()
  if (force && !played) {
    UiMessage.warning('浏览器已拦截音频播放，请检查站点声音权限')
  }
}

function toggleSound() {
  soundEnabled.value = !soundEnabled.value
  if (soundEnabled.value) {
    unlockAlarmAudio()
    void triggerAlertSound(true)
  }
}

function releaseFloorPlan() {
  floorPlanKey = ''
  planLoader.cancel()
  if (floorPlanUrl.value) URL.revokeObjectURL(floorPlanUrl.value)
  floorPlanUrl.value = ''
}

async function loadFloorContext(floorId) {
  if (!sitesEnabled.value || !floorId) {
    floorMonitor.value = null
    floorCameras.value = []
    releaseFloorPlan()
    return
  }
  if (camerasEnabled.value) {
    void floorCamLoader
      .run(signal => api(`/api/v1/cameras?floorId=${encodeURIComponent(floorId)}`, { signal }))
      .then(res => {
        if (res && !disposed) floorCameras.value = res.items || []
      })
      .catch(() => {
        if (!disposed) floorCameras.value = []
      })
  }
  try {
    const mon = await floorLoader.run(signal => api(`/api/v1/sites/floors/${encodeURIComponent(floorId)}/monitor`, { signal }))
    if (!mon || disposed) return
    floorMonitor.value = mon
    if (mon.floor?.hasPlan) {
      const nextKey = `${floorId}:${mon.floor.version}`
      if (floorPlanKey !== nextKey) {
        releaseFloorPlan()
        const blob = await planLoader.run(signal => apiBlob(`/api/v1/sites/floors/${encodeURIComponent(floorId)}/plan`, { signal }))
        if (blob && !disposed) {
          floorPlanUrl.value = URL.createObjectURL(blob)
          floorPlanKey = nextKey
        }
      }
    } else {
      releaseFloorPlan()
    }
  } catch (err) {
    if (!isAbort(err) && !disposed) releaseFloorPlan()
  }
}

function stopAiPoll() {
  if (aiPollTimer) window.clearTimeout(aiPollTimer)
  aiPollTimer = 0
}

async function pollFocusAi(jobId, alarmId, token) {
  if (disposed || token !== aiViewToken) return
  try {
    const progress = await api(`/api/v1/ai/alarm-analysis/${encodeURIComponent(alarmId)}/progress/${encodeURIComponent(jobId)}`)
    if (disposed || token !== aiViewToken) return
    focusAnalysisProgress.value = progress
    if (progress.status === 'succeeded') {
      focusAnalysis.value = progress.analysis || null
      focusAnalysisLoading.value = false
      UiMessage.success('云端 AI 告警归因已完成')
      return
    }
    if (progress.status === 'failed') {
      focusAnalysis.value = progress.analysis || null
      focusAnalysisLoading.value = false
      notifyError(progress.error || '云端 AI 研判失败')
      return
    }
    aiPollTimer = window.setTimeout(() => void pollFocusAi(jobId, alarmId, token), 1000)
  } catch (err) {
    if (disposed || token !== aiViewToken) return
    focusAnalysisLoading.value = false
    stopAiPoll()
    notifyError(err)
  }
}

async function loadFocusDetails(alarm) {
  telemetryLoader.cancel()
  stopAiPoll()
  const token = ++aiViewToken
  focusTelemetry.value = null
  focusAnalysis.value = null
  focusAnalysisProgress.value = null
  focusAnalysisLoading.value = false

  if (!alarm) return

  // Sync map floor automatically to focus alarm's floor when available
  if (sitesEnabled.value && alarm.location?.floorId && alarm.location.floorId !== selectedFloorId.value) {
    selectedFloorId.value = alarm.location.floorId
  }

  // Load device live telemetry
  if (alarm.deviceId) {
    void telemetryLoader
      .run(signal =>
        api(`/api/v1/devices/${encodeURIComponent(alarm.deviceId)}/latest`, { signal }).catch(err => {
          if (err?.status === 404) return null
          throw err
        })
      )
      .then(res => {
        if (!disposed && focusAlarm.value?.alarmId === alarm.alarmId) focusTelemetry.value = res
      })
      .catch(() => {})
  }

  // Load saved Cloud AI analysis or running progress
  if (aiEnabled.value && alarm.alarmId) {
    const [savedRes, progRes] = await Promise.allSettled([
      api(`/api/v1/ai/alarm-analysis/${encodeURIComponent(alarm.alarmId)}`),
      api(`/api/v1/ai/alarm-analysis/${encodeURIComponent(alarm.alarmId)}/progress`)
    ])
    if (disposed || token !== aiViewToken) return
    focusAnalysis.value = savedRes.status === 'fulfilled' ? savedRes.value : null
    if (progRes.status === 'fulfilled' && progRes.value) {
      focusAnalysisProgress.value = progRes.value
      if (progRes.value.status === 'running') {
        focusAnalysisLoading.value = true
        void pollFocusAi(progRes.value.jobId, alarm.alarmId, token)
      } else if (progRes.value.status === 'succeeded' && progRes.value.analysis) {
        focusAnalysis.value = progRes.value.analysis
      }
    }
  }
}

async function runFocusAi(alarm) {
  if (!alarm?.alarmId || !canRunAi.value || focusAnalysisLoading.value) return
  stopAiPoll()
  const token = ++aiViewToken
  focusAnalysisLoading.value = true
  focusAnalysisProgress.value = { status: 'running', message: '正在提交云端 AI 研判任务…', progress: 8 }
  try {
    const job = await api(`/api/v1/ai/alarm-analysis/${encodeURIComponent(alarm.alarmId)}/run`, { method: 'POST', body: '{}' })
    if (disposed || token !== aiViewToken) return
    focusAnalysisProgress.value = job
    if (job.status === 'succeeded') {
      focusAnalysis.value = job.analysis || null
      focusAnalysisLoading.value = false
      UiMessage.success('云端 AI 告警归因已完成')
      return
    }
    await pollFocusAi(job.jobId, alarm.alarmId, token)
  } catch (err) {
    if (disposed || token !== aiViewToken) return
    focusAnalysisLoading.value = false
    notifyError(err)
  }
}

function pickDefaultFloor(siteData) {
  const floors = siteData?.floors || []
  if (!floors.length) return ''
  const bldById = new Map((siteData?.buildings || []).map(b => [b.id, b]))
  const candidates = selectedUnitId.value
    ? floors.filter(f => bldById.get(f.buildingId)?.unitId === selectedUnitId.value)
    : floors
  const list = candidates.length ? candidates : floors
  const alarmFloorId = focusAlarm.value?.location?.floorId
  if (alarmFloorId && list.some(f => f.id === alarmFloorId)) return alarmFloorId
  const withPlan = list.find(f => f.plan)
  return (withPlan || list[0]).id
}

async function loadAll(options = {}) {
  const seq = ++mainSeq
  loading.value = true
  const tzOffset = -new Date().getTimezoneOffset()
  try {
    const [dash, activeRes, ackedRes, comp, siteRes, camRes, repList] = await Promise.all([
      api(`/api/v1/dashboard?days=${trendDays.value}&offset=${tzOffset}`).catch(() => null),
      api('/api/v1/alarms?status=ACTIVE&page=1&pageSize=30').catch(() => ({ items: [] })),
      api('/api/v1/alarms?status=ACKED&page=1&pageSize=15').catch(() => ({ items: [] })),
      api('/api/v1/reports/fire-compliance').catch(() => null),
      sitesEnabled.value ? api('/api/v1/sites').catch(() => null) : Promise.resolve(null),
      camerasEnabled.value ? api('/api/v1/cameras').catch(() => null) : Promise.resolve(null),
      inspectionEnabled.value
        ? api('/api/v1/ai/health-inspection/reports?page=1&pageSize=1').catch(() => null)
        : Promise.resolve(null)
    ])
    if (disposed || seq !== mainSeq) return

    if (dash) dashboard.value = dash
    if (comp) compliance.value = comp
    if (siteRes) sites.value = { units: siteRes.units || [], buildings: siteRes.buildings || [], floors: siteRes.floors || [] }
    else if (sitesEnabled.value && !sites.value.floors.length && centerMode.value === 'floorplan') {
      centerMode.value = camerasEnabled.value ? 'video' : 'overview'
    }
    if (camRes) {
      allCameras.value = camRes.items || []
      mediaConfigured.value = camRes.mediaConfigured !== false
    }

    // Merge ACTIVE + ACKED alarms deduplicated by alarmId
    const byId = new Map()
    for (const item of [...(activeRes?.items || []), ...(ackedRes?.items || [])]) {
      if (item?.alarmId && !byId.has(item.alarmId)) byId.set(item.alarmId, item)
    }
    const merged = sortWallboardAlarms([...byId.values()])
    rawAlarms.value = merged

    // Detect newly raised high/critical active alarms for auto-focus & audio
    if (initializedAlarms) {
      const newlyRaised = merged.filter(
        a =>
          !knownAlarmIds.has(a.alarmId) &&
          String(a.status || '').toUpperCase() === 'ACTIVE' &&
          ['CRITICAL', 'HIGH'].includes(String(a.alarmLevel || '').toUpperCase())
      )
      if (newlyRaised.length) {
        const urgent = newlyRaised[0]
        pushRealtimeLog(`新${alarmLevel(urgent.alarmLevel)}告警：${urgent.deviceName || urgent.deviceId} · ${alarmType(urgent.alarmType)}`, 'danger')
        if (autoPopup.value) {
          focusAlarmId.value = urgent.alarmId
          if (sitesEnabled.value && urgent.location?.floorId) {
            selectedFloorId.value = urgent.location.floorId
            centerMode.value = 'floorplan'
          } else if (camerasEnabled.value) {
            centerMode.value = 'video'
          }
        }
        void triggerAlertSound(false)
      }
    }
    knownAlarmIds = new Set(merged.map(a => a.alarmId))
    initializedAlarms = true

    // Maintain valid focus alarm
    if (activeAlarms.value.length) {
      if (!focusAlarmId.value || !activeAlarms.value.some(a => a.alarmId === focusAlarmId.value)) {
        focusAlarmId.value = activeAlarms.value[0].alarmId
      }
    } else {
      focusAlarmId.value = ''
    }

    // Ensure a valid floor is selected when sites are enabled
    if (sitesEnabled.value) {
      const allFloors = sites.value.floors || []
      if (!selectedFloorId.value || !allFloors.some(f => f.id === selectedFloorId.value)) {
        selectedFloorId.value = pickDefaultFloor(sites.value)
      } else if (options.refreshFloor !== false) {
        void loadFloorContext(selectedFloorId.value)
      }
    } else if (centerMode.value === 'floorplan') {
      centerMode.value = camerasEnabled.value ? 'video' : 'overview'
    }

    // Load unresolved high-risk hazards from latest inspection report
    const latestReportId = comp?.hazards?.reportId || repList?.items?.[0]?.reportId
    if (inspectionEnabled.value && latestReportId) {
      const rep = await api(`/api/v1/ai/health-inspection/reports/${encodeURIComponent(latestReportId)}?limit=50&offset=0`).catch(
        () => null
      )
      if (!disposed && seq === mainSeq) {
        const sevRank = { CRITICAL: 4, HIGH: 3, MEDIUM: 2, LOW: 1, INFO: 0 }
        topHazards.value = (rep?.items || [])
          .filter(it => {
            const sev = String(it.severity || '').toUpperCase()
            const st = it.actions?.at(-1)?.status || 'pending'
            return sev !== 'INFO' && st !== 'resolved'
          })
          .sort((a, b) => (sevRank[String(b.severity || '').toUpperCase()] || 0) - (sevRank[String(a.severity || '').toUpperCase()] || 0))
          .slice(0, 8)
      }
    } else {
      topHazards.value = []
    }

    lastSyncAt.value = Date.now()
    loadError.value = ''
  } catch (err) {
    if (!disposed && seq === mainSeq) {
      loadError.value = err?.message || '态势数据同步失败，请稍后重试'
    }
  } finally {
    if (!disposed && seq === mainSeq) loading.value = false
  }
}

async function changeTrendDays(nextDays) {
  if (trendDays.value === nextDays) return
  trendDays.value = nextDays
  const tzOffset = -new Date().getTimezoneOffset()
  try {
    const dash = await api(`/api/v1/dashboard?days=${nextDays}&offset=${tzOffset}`)
    if (!disposed && dash) dashboard.value = dash
  } catch (err) {
    if (!disposed) notifyError(err)
  }
}

async function ackAlarm(alarm) {
  if (!alarm?.alarmId || !canAck.value || ackingId.value) return
  ackingId.value = alarm.alarmId
  try {
    await api(`/api/v1/alarms/${encodeURIComponent(alarm.alarmId)}/actions`, {
      method: 'POST',
      body: JSON.stringify({ action: 'ACKED' })
    })
    UiMessage.success(`已确认接警：${alarm.deviceName || alarm.deviceId}`)
    pushRealtimeLog(`已接警确认：${alarm.deviceName || alarm.deviceId}`, 'success')
    await loadAll()
  } catch (err) {
    notifyError(err)
  } finally {
    ackingId.value = ''
  }
}

function focusAndLocate(alarm) {
  if (!alarm) return
  focusAlarmId.value = alarm.alarmId
  if (sitesEnabled.value && alarm.location?.floorId) {
    selectedFloorId.value = alarm.location.floorId
    centerMode.value = 'floorplan'
  }
}

function focusAndVideo(alarm) {
  if (!alarm) return
  focusAlarmId.value = alarm.alarmId
  if (camerasEnabled.value) centerMode.value = 'video'
}

function toggleUnitFilter(unitId) {
  if (!unitId || unitId === '__unassigned__') return
  selectedUnitId.value = selectedUnitId.value === unitId ? '' : unitId
}

// Inline quick disposition modal handlers
function openDisposition(alarm) {
  if (!alarm || !canDispose.value) return
  dispAlarm.value = alarm
  dispError.value = ''
  const existing = alarm.disposition || {}
  dispForm.result = existing.result || 'FALSE_ALARM'
  dispForm.rootCauseCategory = existing.rootCauseCategory || ''
  dispForm.rootCauseDetail = existing.rootCauseDetail || ''
  dispForm.notes = existing.notes || ''
  dispForm.closeAfterSave = canAck.value && alarm.status !== 'CLOSED'
}

async function submitDisposition() {
  const alarm = dispAlarm.value
  if (!alarm || dispSaving.value) return
  if (!dispForm.result) {
    dispError.value = '请选择核实结论'
    return
  }
  dispSaving.value = true
  dispError.value = ''
  try {
    await api(`/api/v1/alarms/${encodeURIComponent(alarm.alarmId)}/disposition`, {
      method: 'POST',
      body: JSON.stringify({
        result: dispForm.result,
        rootCauseCategory: dispForm.rootCauseCategory,
        rootCauseDetail: dispForm.rootCauseDetail.trim(),
        notes: dispForm.notes.trim()
      })
    })
    if (dispForm.closeAfterSave && canAck.value) {
      await api(`/api/v1/alarms/${encodeURIComponent(alarm.alarmId)}/actions`, {
        method: 'POST',
        body: JSON.stringify({ action: 'CLOSED' })
      })
    }
    UiMessage.success(dispForm.closeAfterSave ? '核实结论已保存并关闭告警' : '核实结论与根因已保存')
    pushRealtimeLog(`已核实处置：${alarm.deviceName || alarm.deviceId}（${dispositionResults[dispForm.result] || dispForm.result}）`, 'success')
    dispAlarm.value = null
    await loadAll()
  } catch (err) {
    dispError.value = err?.message || '保存核实结论失败'
  } finally {
    dispSaving.value = false
  }
}

// Auto-cycle floors every 15s when enabled and no unacked critical alarm is demanding focus
function startOrStopCycle() {
  if (cycleTimer) {
    window.clearInterval(cycleTimer)
    cycleTimer = 0
  }
  if (!autoCycle.value) return
  cycleTimer = window.setInterval(() => {
    if (disposed || !sitesEnabled.value || centerMode.value !== 'floorplan') return
    if (criticalAlarms.value.some(a => a.status === 'ACTIVE')) return
    const floors = (sites.value.floors || []).filter(f => f.plan)
    const pool = floors.length > 1 ? floors : sites.value.floors || []
    if (pool.length <= 1) return
    const idx = pool.findIndex(f => f.id === selectedFloorId.value)
    selectedFloorId.value = pool[(idx + 1) % pool.length].id
  }, 15000)
}

function toggleFullscreen() {
  if (document.fullscreenElement) {
    void document.exitFullscreen().catch(() => {})
  } else {
    void document.documentElement.requestFullscreen?.().catch(() => {})
  }
}

function onFullscreenChange() {
  isFullscreen.value = Boolean(document.fullscreenElement)
}

function onKeyDown(e) {
  if (e.key === 'Escape' && dispAlarm.value) {
    dispAlarm.value = null
  }
}

// Watchers
watch(
  () => focusAlarm.value?.alarmId,
  () => {
    void loadFocusDetails(focusAlarm.value)
  }
)

watch(selectedFloorId, id => {
  if (id) void loadFloorContext(id)
})

watch(selectedUnitId, () => {
  if (sitesEnabled.value) {
    const nextFloor = pickDefaultFloor(sites.value)
    if (nextFloor && nextFloor !== selectedFloorId.value) selectedFloorId.value = nextFloor
  }
})

watch(autoCycle, startOrStopCycle)

// Realtime channel integration
useRealtime(
  ['alarm', 'state', 'refresh'],
  events => {
    if (disposed) return
    for (const ev of events.slice(0, 3)) {
      if (ev.kind === 'alarm' && ev.data) {
        const name = ev.data.deviceName || ev.data.deviceId || '监测点位'
        const st = String(ev.data.status || '').toUpperCase()
        if (st === 'ACTIVE') {
          pushRealtimeLog(`告警触发：${name} · ${alarmType(ev.data.alarmType)}`, 'danger')
        } else if (st === 'RECOVERED' || st === 'CLOSED') {
          pushRealtimeLog(`告警${st === 'RECOVERED' ? '恢复' : '关闭'}：${name}`, 'success')
        }
      } else if (ev.kind === 'state' && ev.data?.deviceId) {
        const st = String(ev.data.businessStatus || '').toUpperCase()
        if (st === 'ONLINE' || st === 'OFFLINE') {
          pushRealtimeLog(`设备${st === 'ONLINE' ? '上线' : '离线'}：${ev.data.deviceName || ev.data.deviceId}`, st === 'ONLINE' ? 'success' : 'warning')
        }
      }
    }
    void loadAll()
  },
  { debounce: 450 }
)

onMounted(() => {
  updateClock()
  clockTimer = window.setInterval(updateClock, 1000)
  document.addEventListener('fullscreenchange', onFullscreenChange)
  window.addEventListener('keydown', onKeyDown)
  window.addEventListener('pointerdown', unlockAlarmAudio, { once: true, capture: true })
  if (!sitesEnabled.value) {
    centerMode.value = camerasEnabled.value ? 'video' : 'overview'
  }
  pushRealtimeLog('消控室态势大屏已上线，实时订阅已就绪', 'info')
  startOrStopCycle()
  void loadAll()
})

onBeforeUnmount(() => {
  disposed = true
  window.clearInterval(clockTimer)
  window.clearInterval(cycleTimer)
  stopAiPoll()
  document.removeEventListener('fullscreenchange', onFullscreenChange)
  window.removeEventListener('keydown', onKeyDown)
  floorLoader.cancel()
  floorCamLoader.cancel()
  telemetryLoader.cancel()
  releaseFloorPlan()
})
</script>

<template>
  <div class="wb-root" :class="`posture-${systemPosture.key}`">
    <!-- Subtle cyber coordinate background & emergency perimeter aura -->
    <div class="wb-bg-grid" aria-hidden="true" />
    <div v-if="systemPosture.key === 'critical'" class="wb-emergency-vignette" aria-hidden="true" />

    <!-- TOP SYMMETRIC COMMAND HEADER -->
    <header class="wb-topbar">
      <div class="wb-topbar__wing wb-topbar__wing--left">
        <button
          type="button"
          class="wb-link-pill"
          :class="`is-${realtimeBadge.tone}`"
          :title="realtimeBadge.tone === 'ok' ? '实时事件通道正常' : '点击立即重连实时通道'"
          @click="retryRealtime"
        >
          <i />
          <span>{{ realtimeBadge.text }}</span>
        </button>

        <span class="wb-posture-pill" :class="`is-${systemPosture.key}`">
          <ShieldAlert v-if="systemPosture.key === 'critical'" />
          <AlertTriangle v-else-if="systemPosture.key === 'warning'" />
          <ShieldCheck v-else />
          {{ systemPosture.label }}
        </span>

        <select
          v-if="unitOptions.length > 1"
          v-model="selectedUnitId"
          class="wb-unit-select"
          aria-label="按联网单位筛选态势"
        >
          <option value="">全部联网单位（{{ unitOptions.length }}）</option>
          <option v-for="u in unitOptions" :key="u.id" :value="u.id">{{ u.name }}</option>
        </select>
      </div>

      <div class="wb-topbar__center">
        <svg class="wb-crest-svg" viewBox="0 0 540 50" preserveAspectRatio="none" aria-hidden="true">
          <defs>
            <linearGradient id="wb-crest-stroke" x1="0" y1="0" x2="1" y2="0">
              <stop offset="0%" stop-color="#38bdf8" stop-opacity="0" />
              <stop offset="20%" stop-color="#38bdf8" stop-opacity="0.7" />
              <stop offset="50%" stop-color="#7dd3fc" stop-opacity="0.95" />
              <stop offset="80%" stop-color="#38bdf8" stop-opacity="0.7" />
              <stop offset="100%" stop-color="#38bdf8" stop-opacity="0" />
            </linearGradient>
            <linearGradient id="wb-crest-fill" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stop-color="#0ea5e9" stop-opacity="0.22" />
              <stop offset="100%" stop-color="#030916" stop-opacity="0.05" />
            </linearGradient>
          </defs>
          <path d="M12,2 L528,2 L494,45 L46,45 Z" fill="url(#wb-crest-fill)" />
          <path d="M6,2 L534,2 M44,46 L496,46 M14,3 L44,46 M526,3 L496,46" stroke="url(#wb-crest-stroke)" stroke-width="1.4" fill="none" />
        </svg>
        <div class="wb-brand-title">
          <Flame class="wb-brand-flame" />
          <h1>烽哨 FirePulse · 消控室值守态势指挥中心</h1>
        </div>
        <span class="wb-scan-line" aria-hidden="true" />
      </div>

      <div class="wb-topbar__wing wb-topbar__wing--right">
        <div class="wb-clock" aria-label="当前时间">
          <strong>{{ timeClock }}</strong>
          <small>{{ dateClock }}</small>
        </div>

        <div class="wb-toolbar">
          <button
            type="button"
            class="wb-tbtn"
            :class="{ active: autoPopup }"
            title="新紧急/高危告警到达时自动锁定焦点并定位"
            @click="autoPopup = !autoPopup"
          >
            <BellRing /><span>自动聚焦</span>
          </button>
          <button
            type="button"
            class="wb-tbtn"
            :class="{ active: soundEnabled }"
            :title="soundEnabled ? '声光警报已开启，点击静音' : '已静音，点击开启并试听'"
            @click="toggleSound"
          >
            <Volume2 v-if="soundEnabled" /><VolumeX v-else /><span>{{ soundEnabled ? '声光开' : '静音' }}</span>
          </button>
          <button
            v-if="sitesEnabled"
            type="button"
            class="wb-tbtn"
            :class="{ active: autoCycle }"
            title="常态无紧急火警时每 15 秒自动轮巡各楼层平面图"
            @click="autoCycle = !autoCycle"
          >
            <Pause v-if="autoCycle" /><Play v-else /><span>轮巡</span>
          </button>
          <button type="button" class="wb-tbtn" :disabled="loading" title="立即刷新全屏态势" @click="loadAll">
            <RefreshCw :class="{ 'is-spin': loading }" />
          </button>
          <button type="button" class="wb-tbtn" :title="isFullscreen ? '退出全屏' : '全屏值守'" @click="toggleFullscreen">
            <Minimize2 v-if="isFullscreen" /><Maximize2 v-else />
          </button>
          <button type="button" class="wb-tbtn wb-tbtn--exit" @click="emit('navigate', 'dashboard')">
            <ArrowLeft /><span>后台</span>
          </button>
        </div>
      </div>
    </header>

    <!-- EMERGENCY BROADCAST TICKER (only visible when critical or unacked high alarms exist) -->
    <div v-if="highUrgentAlarms.length" class="wb-ticker" role="alert">
      <div class="wb-ticker__badge">
        <Flame />
        <span>{{ criticalAlarms.length ? `紧急火警 ${criticalAlarms.length} 条` : `高危警情 ${highUrgentAlarms.length} 条` }}</span>
      </div>
      <div class="wb-ticker__body">
        <strong>{{ highUrgentAlarms[0].deviceName || highUrgentAlarms[0].deviceId }}</strong>
        <span>{{ alarmType(highUrgentAlarms[0].alarmType) }} · {{ alarmHeadline(highUrgentAlarms[0]) }}</span>
        <small v-if="alarmLocationText(highUrgentAlarms[0])">[{{ alarmLocationText(highUrgentAlarms[0]) }}]</small>
        <time>持续 {{ formatElapsedMs(alarmElapsedMs(highUrgentAlarms[0], nowMs)) }}</time>
      </div>
      <div class="wb-ticker__ops">
        <button type="button" @click="focusAndLocate(highUrgentAlarms[0])">立即聚焦</button>
        <button
          v-if="canAck && highUrgentAlarms[0].status === 'ACTIVE'"
          type="button"
          class="is-ack"
          :disabled="ackingId === highUrgentAlarms[0].alarmId"
          @click="ackAlarm(highUrgentAlarms[0])"
        >
          <Check />一键接警
        </button>
      </div>
    </div>

    <!-- INLINE SYNC ERROR BANNER -->
    <div v-if="loadError" class="wb-error-bar">
      <span>{{ loadError }}（上次成功同步：{{ lastSyncAt ? formatTime(lastSyncAt) : '—' }}）</span>
      <button type="button" @click="loadAll">立即重试</button>
    </div>

    <!-- TOP 6-COLUMN GLOWING KPI RIBBON -->
    <section class="wb-kpi-ribbon" aria-label="核心运行指标">
      <button type="button" class="wb-kpi is-emerald" @click="can('menu:devices') && emit('navigate', 'devices')">
        <div class="wb-kpi__top">
          <span>设备在线率</span>
          <Cpu />
        </div>
        <strong>{{ onlineStats.onlineRateText }}</strong>
        <div class="wb-kpi__sub">
          <span>在线 {{ compactCount(onlineStats.online) }} / 总 {{ compactCount(onlineStats.total) }} 台</span>
        </div>
        <div class="wb-kpi__bar"><i :style="{ width: `${onlineStats.onlinePercent}%` }" /></div>
      </button>

      <button
        type="button"
        class="wb-kpi"
        :class="kpiCriticalCount ? 'is-crimson' : kpiActiveTotal ? 'is-amber' : 'is-cyan'"
        @click="can('menu:alarms') && emit('navigate', 'alarms')"
      >
        <div class="wb-kpi__top">
          <span>当前活动告警</span>
          <AlertTriangle />
        </div>
        <strong>{{ compactCount(kpiActiveTotal) }}</strong>
        <div class="wb-kpi__sub">
          <span>紧急 {{ kpiCriticalCount }} · 高危 {{ kpiHighUrgentCount }} 条</span>
        </div>
      </button>

      <div class="wb-kpi" :class="unackedActiveCount > 0 ? 'is-amber' : 'is-cyan'">
        <div class="wb-kpi__top">
          <span>待确认接警</span>
          <BellRing />
        </div>
        <strong>{{ compactCount(unackedActiveCount) }}</strong>
        <div class="wb-kpi__sub">
          <span>已接警处置中 {{ ackedOngoingCount }} 条</span>
        </div>
      </div>

      <div class="wb-kpi is-cyan">
        <div class="wb-kpi__top">
          <span>本月 3 分钟 SLA</span>
          <Gauge />
        </div>
        <strong>{{ slaStats.rate3Text }}</strong>
        <div class="wb-kpi__sub">
          <span>均耗 {{ slaStats.avgAckText }} · 5分 {{ slaStats.rate5Text }}</span>
        </div>
      </div>

      <button type="button" class="wb-kpi is-indigo" @click="can('menu:hazards') && emit('navigate', 'hazards')">
        <div class="wb-kpi__top">
          <span>隐患整改闭环率</span>
          <Wrench />
        </div>
        <strong>{{ hazardStats.rateText }}</strong>
        <div class="wb-kpi__sub">
          <span>已消 {{ hazardStats.resolved }} / 待改 {{ hazardStats.unresolved }} 项</span>
        </div>
        <div class="wb-kpi__bar"><i :style="{ width: `${hazardStats.ratePercent}%` }" /></div>
      </button>

      <button
        v-if="camerasEnabled"
        type="button"
        class="wb-kpi is-teal"
        @click="centerMode = 'video'"
      >
        <div class="wb-kpi__top">
          <span>视频监控通道</span>
          <Video />
        </div>
        <strong>{{ onlineCameraCount }}<small>/{{ allCameras.length }}</small></strong>
        <div class="wb-kpi__sub">
          <span>{{ mediaConfigured ? '流媒体在线 · 点击监看' : '流媒体未配置' }}</span>
        </div>
      </button>
      <button
        v-else
        type="button"
        class="wb-kpi is-teal"
        @click="can('menu:sites') && emit('navigate', 'sites')"
      >
        <div class="wb-kpi__top">
          <span>联网场所覆盖</span>
          <Building2 />
        </div>
        <strong>{{ sites.units.length }}<small>家</small></strong>
        <div class="wb-kpi__sub">
          <span>{{ sites.buildings.length }} 栋建筑 · {{ sites.floors.length }} 个楼层</span>
        </div>
      </button>
    </section>

    <!-- MAIN 3-COLUMN TACTICAL COMMAND GRID -->
    <main class="wb-grid">
      <!-- LEFT COLUMN: ALARM QUEUE + DEVICE HEALTH RING + UNIT/PRODUCT RANKS -->
      <section class="wb-col wb-col--left">
        <div class="wb-panel wb-panel--grow" :class="{ 'is-alert-panel': criticalAlarms.length > 0 }">
          <span class="wb-corner tl" /><span class="wb-corner tr" /><span class="wb-corner bl" /><span class="wb-corner br" />
          <header class="wb-phead">
            <strong><AlertTriangle />实时警情指挥队列</strong>
            <span class="wb-phead__meta">{{ lastSyncAt ? `同步 ${formatTime(lastSyncAt).slice(-8)}` : '' }}</span>
          </header>
          <WallboardAlarmQueue
            :alarms="activeAlarms"
            :focus-alarm-id="focusAlarm?.alarmId || ''"
            :now-ms="nowMs"
            :acking-id="ackingId"
            :cameras-enabled="camerasEnabled"
            :sites-enabled="sitesEnabled"
            :can-ack="canAck"
            :realtime-log="realtimeLog"
            @select="id => (focusAlarmId = id)"
            @ack="ackAlarm"
            @locate="focusAndLocate"
            @watch-video="focusAndVideo"
            @open-alarms="emit('navigate', 'alarms')"
          />
        </div>

        <div class="wb-panel wb-panel--compact">
          <span class="wb-corner tl" /><span class="wb-corner tr" /><span class="wb-corner bl" /><span class="wb-corner br" />
          <header class="wb-phead">
            <strong><Cpu />设备健康与链路快照</strong>
            <span class="wb-phead__meta">总计 {{ compactCount(onlineStats.total) }} 台</span>
          </header>
          <div class="wb-health-body">
            <div class="wb-donut">
              <svg viewBox="0 0 120 120" role="img" :aria-label="`设备在线率 ${onlineStats.onlineRateText}`">
                <circle cx="60" cy="60" r="46" fill="none" stroke="rgba(30, 52, 88, 0.72)" stroke-width="11" />
                <circle
                  v-for="seg in visibleDeviceRings"
                  :key="seg.key"
                  cx="60"
                  cy="60"
                  r="46"
                  fill="none"
                  :stroke="seg.color"
                  stroke-width="11"
                  pathLength="100"
                  :stroke-dasharray="seg.dash"
                  :stroke-dashoffset="-seg.offset"
                  transform="rotate(-90 60 60)"
                  :opacity="hoveredStateKey && hoveredStateKey !== seg.key ? 0.25 : 1"
                />
              </svg>
              <div class="wb-donut__center">
                <strong>{{ hoveredState ? compactCount(hoveredState.count) : onlineStats.onlineRateText }}</strong>
                <small>{{ hoveredState ? hoveredState.name : '在线率' }}</small>
              </div>
            </div>

            <div class="wb-donut-legend">
              <div
                v-for="seg in deviceRings"
                :key="seg.key"
                class="wb-legend-row"
                @mouseenter="hoveredStateKey = seg.key"
                @mouseleave="hoveredStateKey = ''"
              >
                <i :style="{ background: seg.color }" />
                <span>{{ seg.name }}</span>
                <b>{{ compactCount(seg.count) }}</b>
                <small>{{ seg.percent.toFixed(0) }}%</small>
              </div>
            </div>
          </div>

          <div class="wb-link-bars">
            <div class="wb-link-bar">
              <div class="wb-link-bar__meta">
                <span>通信连接</span>
                <b>{{ connectionSummary.connected }}/{{ connectionSummary.total }} ({{ connectionSummary.rate }}%)</b>
              </div>
              <div class="wb-bar-track"><div class="wb-bar-fill is-emerald" :style="{ width: `${connectionSummary.rate}%` }" /></div>
            </div>
            <div class="wb-link-bar">
              <div class="wb-link-bar__meta">
                <span>数据活跃</span>
                <b>{{ dataActivitySummary.active }}/{{ dataActivitySummary.total }} ({{ dataActivitySummary.rate }}%)</b>
              </div>
              <div class="wb-bar-track"><div class="wb-bar-fill is-cyan" :style="{ width: `${dataActivitySummary.rate}%` }" /></div>
            </div>
          </div>
        </div>

        <div class="wb-panel wb-panel--medium">
          <span class="wb-corner tl" /><span class="wb-corner tr" /><span class="wb-corner bl" /><span class="wb-corner br" />
          <header class="wb-phead">
            <strong><Building2 />{{ leftBottomTab === 'units' ? '单位在线率态势' : '消防设备品类分布' }}</strong>
            <div class="wb-mini-tabs">
              <button type="button" :class="{ active: leftBottomTab === 'units' }" @click="leftBottomTab = 'units'">单位</button>
              <button type="button" :class="{ active: leftBottomTab === 'products' }" @click="leftBottomTab = 'products'">品类</button>
            </div>
          </header>

          <div v-if="leftBottomTab === 'units'" class="wb-scroll">
            <p v-if="!compliance?.unitOnlineRanks?.length" class="wb-empty">暂无单位在线率统计</p>
            <button
              v-for="u in (compliance?.unitOnlineRanks || []).slice(0, 8)"
              :key="u.unitId"
              type="button"
              class="wb-rank-row wb-rank-row--clickable"
              :class="{ active: selectedUnitId === u.unitId }"
              :title="u.unitId !== '__unassigned__' ? '点击按该单位筛选大屏态势' : ''"
              @click="toggleUnitFilter(u.unitId)"
            >
              <div class="wb-rank-row__meta">
                <span class="wb-rank-row__name">{{ u.unitName }}</span>
                <span class="wb-rank-row__nums">
                  <em v-if="u.alarmCount > 0" class="wb-rank-alarm">{{ u.alarmCount }} 警</em>
                  <b>{{ u.onlineCount }}/{{ u.totalDevices }}</b>
                  <small>{{ Math.round(u.onlineRate * 100) }}%</small>
                </span>
              </div>
              <div class="wb-bar-track">
                <div
                  class="wb-bar-fill"
                  :class="u.onlineRate >= 0.9 ? 'is-emerald' : u.onlineRate >= 0.7 ? 'is-amber' : 'is-crimson'"
                  :style="{ width: `${Math.round(u.onlineRate * 100)}%` }"
                />
              </div>
            </button>
          </div>

          <div v-else class="wb-scroll">
            <p v-if="!productRows.length" class="wb-empty">暂无设备模板分布数据</p>
            <div v-for="p in productRows" :key="p.key" class="wb-rank-row">
              <div class="wb-rank-row__meta">
                <span class="wb-rank-row__name" :title="p.name">{{ p.name }}</span>
                <span class="wb-rank-row__nums">
                  <b>{{ compactCount(p.count) }} 台</b>
                  <small>{{ p.share.toFixed(0) }}%</small>
                </span>
              </div>
              <div class="wb-bar-track">
                <div class="wb-bar-fill is-cyan" :style="{ width: `${p.barPercent}%` }" />
              </div>
            </div>
          </div>
        </div>
      </section>

      <!-- CENTER COLUMN: COMMAND STAGE + FOCUS AI & TELEMETRY DOCK -->
      <section class="wb-panel wb-panel--center" :class="{ 'is-alert-panel': Boolean(focusAlarm) }">
        <span class="wb-corner tl" /><span class="wb-corner tr" /><span class="wb-corner bl" /><span class="wb-corner br" />
        <WallboardCenterStage
          v-model:mode="centerMode"
          v-model:selected-floor-id="selectedFloorId"
          v-model:blueprint-mode="blueprintMode"
          :focus-alarm="focusAlarm"
          :sites="sites"
          :selected-unit-id="selectedUnitId"
          :floor-monitor="floorMonitor"
          :floor-plan-url="floorPlanUrl"
          :floor-loading="floorLoading"
          :floor-cameras="floorCameras"
          :all-cameras="allCameras"
          :media-configured="mediaConfigured"
          :cameras-enabled="camerasEnabled"
          :sites-enabled="sitesEnabled"
          :ai-enabled="aiEnabled"
          :can-ack="canAck"
          :can-dispose="canDispose"
          :can-run-ai="canRunAi"
          :now-ms="nowMs"
          :acking-id="ackingId"
          :focus-telemetry="focusTelemetry"
          :focus-telemetry-loading="focusTelemetryLoading"
          :focus-analysis="focusAnalysis"
          :focus-analysis-loading="focusAnalysisLoading"
          :focus-analysis-progress="focusAnalysisProgress"
          :dashboard="dashboard"
          :realtime-log="realtimeLog"
          @ack="ackAlarm"
          @open-disposition="openDisposition"
          @run-ai="runFocusAi"
          @select-alarm="id => (focusAlarmId = id)"
          @navigate="(name, detail) => emit('navigate', name, detail)"
        />
      </section>

      <!-- RIGHT COLUMN: TREND CHART + SLA GAUGE & DISTRIBUTIONS + HAZARD CLOSURE -->
      <section class="wb-col wb-col--right">
        <div class="wb-panel wb-panel--compact">
          <span class="wb-corner tl" /><span class="wb-corner tr" /><span class="wb-corner bl" /><span class="wb-corner br" />
          <header class="wb-phead">
            <strong><Activity />告警发生趋势态势</strong>
            <span class="wb-phead__meta">按日统计</span>
          </header>
          <WallboardTrendChart :items="dashboard?.trend || []" :days="trendDays" :loading="loading" @update:days="changeTrendDays" />
        </div>

        <div class="wb-panel wb-panel--compact">
          <span class="wb-corner tl" /><span class="wb-corner tr" /><span class="wb-corner bl" /><span class="wb-corner br" />
          <header class="wb-phead">
            <strong><Gauge />接警 SLA 与核实归因</strong>
            <span class="wb-phead__meta">{{ compliance?.month || '本月' }}</span>
          </header>

          <div class="wb-sla-top">
            <div class="wb-arc">
              <svg viewBox="0 0 140 82" role="img" :aria-label="`3分钟接警达标率 ${slaStats.rate3Text}`">
                <path
                  d="M 10 74 A 60 60 0 0 1 130 74"
                  fill="none"
                  stroke="rgba(30, 52, 88, 0.78)"
                  stroke-width="10"
                  stroke-linecap="round"
                />
                <path
                  d="M 10 74 A 60 60 0 0 1 130 74"
                  fill="none"
                  :stroke="slaStats.tone"
                  stroke-width="10"
                  stroke-linecap="round"
                  :stroke-dasharray="slaStats.arcDash"
                />
              </svg>
              <div class="wb-arc__val">
                <strong :style="{ color: slaStats.tone }">{{ slaStats.rate3Text }}</strong>
                <small>3 分钟达标</small>
              </div>
            </div>

            <div class="wb-sla-grid">
              <div><span>5 分钟 SLA</span><strong>{{ slaStats.rate5Text }}</strong></div>
              <div><span>平均确认</span><strong>{{ slaStats.avgAckText }}</strong></div>
              <div><span>P90 耗时</span><strong>{{ slaStats.p90AckText }}</strong></div>
              <div><span>核实误报率</span><strong>{{ slaStats.falseRateText }}</strong></div>
            </div>
          </div>

          <div class="wb-subtab-head">
            <div class="wb-mini-tabs">
              <button type="button" :class="{ active: rightStatTab === 'rootCause' }" @click="rightStatTab = 'rootCause'">真实根因</button>
              <button type="button" :class="{ active: rightStatTab === 'falseAlarm' }" @click="rightStatTab = 'falseAlarm'">高频误报</button>
              <button type="button" :class="{ active: rightStatTab === 'alarmTypes' }" @click="rightStatTab = 'alarmTypes'">告警类型</button>
            </div>
            <small>已核实 {{ slaStats.verifiedCount }} 条</small>
          </div>

          <div v-if="rightStatTab === 'rootCause'" class="wb-compact-list">
            <p v-if="!rootCauseRows.length" class="wb-empty is-tight">本月暂无已沉淀真实根因记录</p>
            <div v-for="rc in rootCauseRows" :key="rc.code" class="wb-rank-row">
              <div class="wb-rank-row__meta">
                <span class="wb-rank-row__name">{{ rc.label }}</span>
                <span class="wb-rank-row__nums"><b>{{ rc.count }}</b><small>{{ rc.share.toFixed(0) }}%</small></span>
              </div>
              <div class="wb-bar-track"><div class="wb-bar-fill is-indigo" :style="{ width: `${rc.barPercent}%` }" /></div>
            </div>
          </div>

          <div v-else-if="rightStatTab === 'falseAlarm'" class="wb-compact-list">
            <p v-if="!falseAlarmRows.length" class="wb-empty is-tight">本月无高频误报点位</p>
            <div v-for="dev in falseAlarmRows" :key="dev.deviceId" class="wb-fa-row">
              <span :title="dev.deviceName || dev.deviceId">{{ dev.deviceName || dev.deviceId }}</span>
              <strong>误报 {{ dev.falseAlarms }} <small>/ 共 {{ dev.alarms }}</small></strong>
            </div>
          </div>

          <div v-else class="wb-compact-list">
            <p v-if="!alarmTypeRows.length" class="wb-empty is-tight">所选时段暂无告警类型数据</p>
            <div v-for="tp in alarmTypeRows" :key="tp.key" class="wb-rank-row">
              <div class="wb-rank-row__meta">
                <span class="wb-rank-row__name">{{ tp.name }}</span>
                <span class="wb-rank-row__nums"><b>{{ tp.count }}</b><small>{{ tp.share.toFixed(0) }}%</small></span>
              </div>
              <div class="wb-bar-track"><div class="wb-bar-fill is-amber" :style="{ width: `${tp.barPercent}%` }" /></div>
            </div>
          </div>
        </div>

        <div class="wb-panel wb-panel--grow">
          <span class="wb-corner tl" /><span class="wb-corner tr" /><span class="wb-corner bl" /><span class="wb-corner br" />
          <header class="wb-phead">
            <strong><Wrench />高风险隐患整改闭环</strong>
            <button v-if="can('menu:hazards')" type="button" class="wb-link-btn" @click="emit('navigate', 'hazards')">整改台账</button>
          </header>

          <div class="wb-hazard-strip">
            <span class="is-pend">待改 <b>{{ hazardStats.pending }}</b></span>
            <span class="is-proc">处理 <b>{{ hazardStats.processing }}</b></span>
            <span class="is-chk">复查 <b>{{ hazardStats.rechecked }}</b></span>
            <span class="is-done">已消 <b>{{ hazardStats.resolved }}</b></span>
          </div>

          <div class="wb-scroll">
            <p v-if="!inspectionEnabled" class="wb-empty">当前账号未授权智能巡检模块</p>
            <p v-else-if="!topHazards.length" class="wb-empty">当前无待整改高风险隐患</p>
            <button
              v-for="h in topHazards"
              :key="h.deviceId"
              type="button"
              class="wb-hazard-card"
              @click="can('menu:hazards') && emit('navigate', 'hazards')"
            >
              <div class="wb-hazard-card__head">
                <strong :title="h.deviceName || h.deviceId">{{ h.deviceName || h.deviceId }}</strong>
                <div class="wb-hazard-card__tags">
                  <span class="wb-sev-pill" :class="`tone-${normalizeRiskBadge(h.severity, 'inspection').tone}`">
                    {{ normalizeRiskBadge(h.severity, 'inspection').label }}
                  </span>
                  <span class="wb-act-pill">
                    {{ hazardActionLabels[h.actions?.at(-1)?.status || 'pending'] || '待处理' }}
                  </span>
                </div>
              </div>
              <p>{{ (h.findings || []).join('；') || '待现场复核' }}</p>
            </button>
          </div>
        </div>
      </section>
    </main>

    <!-- INLINE FULLSCREEN-SAFE QUICK DISPOSITION MODAL -->
    <div v-if="dispAlarm" class="wb-modal" role="dialog" aria-modal="true" aria-label="快捷核实处置">
      <div class="wb-modal__box">
        <header class="wb-modal__head">
          <strong><ClipboardCheck />快捷核实处置 · {{ dispAlarm.deviceName || dispAlarm.deviceId }}</strong>
          <button type="button" class="wb-modal__close" aria-label="关闭" @click="dispAlarm = null"><X /></button>
        </header>
        <div class="wb-modal__body">
          <div class="wb-modal__alarm-meta">
            <span>{{ alarmType(dispAlarm.alarmType) }} · {{ alarmLevel(dispAlarm.alarmLevel) }}</span>
            <small>{{ alarmHeadline(dispAlarm) }}</small>
          </div>

          <p v-if="dispError" class="wb-modal__error">{{ dispError }}</p>

          <div class="wb-field">
            <label>核实结论 *</label>
            <div class="wb-radio-pills">
              <button
                v-for="(text, code) in dispositionResults"
                :key="code"
                type="button"
                :class="{ active: dispForm.result === code, 'is-fire': code === 'REAL_FIRE' }"
                @click="dispForm.result = code"
              >
                {{ text }}
              </button>
            </div>
          </div>

          <div class="wb-field">
            <label>真实根因分类（沉淀供云端 AI 归因复用）</label>
            <select v-model="dispForm.rootCauseCategory" class="wb-modal-input">
              <option value="">暂不指定</option>
              <option v-for="(text, code) in rootCauseCategories" :key="code" :value="code">{{ text }}</option>
            </select>
          </div>

          <div class="wb-field">
            <label>真实根因详情（可选）</label>
            <input
              v-model="dispForm.rootCauseDetail"
              type="text"
              maxlength="500"
              class="wb-modal-input"
              placeholder="例如：3F 吊顶施工粉尘触发光电烟感"
            />
          </div>

          <div class="wb-field">
            <label>现场处置说明（可选）</label>
            <textarea
              v-model="dispForm.notes"
              rows="2"
              maxlength="1000"
              class="wb-modal-input"
              placeholder="现场复核情况、应急处置措施等"
            />
          </div>

          <label v-if="canAck && dispAlarm.status !== 'CLOSED'" class="wb-check-row">
            <input v-model="dispForm.closeAfterSave" type="checkbox" />
            <span>保存核实结论后直接关闭该告警</span>
          </label>
        </div>
        <footer class="wb-modal__foot">
          <button type="button" class="wb-tbtn" :disabled="dispSaving" @click="dispAlarm = null">取消</button>
          <button type="button" class="wb-modal__submit" :disabled="dispSaving" @click="submitDisposition">
            {{ dispSaving ? '提交中…' : dispForm.closeAfterSave ? '保存并关闭告警' : '保存核实结论' }}
          </button>
        </footer>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* Dark command center token scope: ensures embedded AlarmLinkedCameras / CameraPlayer also render in cohesive dark HUD styling even when admin shell uses light theme. */
.wb-root {
  --surface: #0b1830;
  --surface-inset: #071226;
  --surface-elevated: #112240;
  --surface-muted: #09162c;
  --surface-hover: #14284b;
  --border: rgba(56, 189, 248, 0.2);
  --border-strong: rgba(56, 189, 248, 0.34);
  --text: #dce8f8;
  --text-strong: #f8fafc;
  --text-secondary: #b7cae3;
  --text-muted: #7e98ba;
  --primary: #38bdf8;
  --primary-soft: rgba(56, 189, 248, 0.18);
  --primary-text: #7dd3fc;
  --danger: #ff4d5a;

  position: relative;
  width: 100%;
  height: 100dvh;
  min-height: 0;
  overflow: hidden;
  background:
    radial-gradient(ellipse 75% 45% at 50% 0%, rgba(14, 165, 233, 0.16), transparent 70%),
    radial-gradient(ellipse 60% 45% at 50% 100%, rgba(30, 64, 175, 0.12), transparent 72%),
    #030916;
  color: #dce8f8;
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px 10px;
  box-sizing: border-box;
  font-variant-numeric: tabular-nums;
}
.wb-root :deep(.alarm-cameras) {
  margin-bottom: 0;
  background: rgba(5, 14, 30, 0.72);
  border-color: rgba(56, 189, 248, 0.22);
}
.wb-bg-grid {
  position: absolute;
  inset: 0;
  pointer-events: none;
  background-image:
    linear-gradient(rgba(56, 189, 248, 0.035) 1px, transparent 1px),
    linear-gradient(90deg, rgba(56, 189, 248, 0.035) 1px, transparent 1px);
  background-size: 36px 36px;
}
.wb-emergency-vignette {
  position: absolute;
  inset: 0;
  pointer-events: none;
  box-shadow: inset 0 0 68px rgba(239, 68, 68, 0.32);
  animation: wb-emergency-breath 2.2s ease-in-out infinite;
  z-index: 1;
}
@keyframes wb-emergency-breath {
  0%,
  100% {
    opacity: 0.6;
  }
  50% {
    opacity: 1;
  }
}
.wb-topbar,
.wb-ticker,
.wb-error-bar,
.wb-kpi-ribbon,
.wb-grid {
  position: relative;
  z-index: 2;
}

/* ---------- TOP COMMAND HEADER ---------- */
.wb-topbar {
  flex: 0 0 auto;
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(360px, 500px) minmax(0, 1fr);
  align-items: center;
  gap: 10px;
  min-height: 50px;
}
.wb-topbar__wing {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.wb-topbar__wing--right {
  justify-content: flex-end;
}
.wb-link-pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 4px 9px;
  border-radius: 999px;
  border: 1px solid rgba(56, 189, 248, 0.25);
  background: rgba(7, 18, 38, 0.82);
  color: #cbd5e1;
  font-size: 11px;
  cursor: pointer;
  white-space: nowrap;
}
.wb-link-pill i {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: #94a3b8;
}
.wb-link-pill.is-ok i {
  background: #10b981;
  box-shadow: 0 0 8px #10b981;
}
.wb-link-pill.is-warn i {
  background: #fbbf24;
  box-shadow: 0 0 8px #fbbf24;
}
.wb-link-pill.is-err i {
  background: #ff4d5a;
  box-shadow: 0 0 8px #ff4d5a;
}
.wb-posture-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 10px;
  border-radius: 999px;
  font-size: 11.5px;
  font-weight: 600;
  white-space: nowrap;
}
.wb-posture-pill svg {
  width: 13px;
  height: 13px;
}
.wb-posture-pill.is-calm {
  background: rgba(16, 185, 129, 0.14);
  border: 1px solid rgba(16, 185, 129, 0.42);
  color: #6ee7b7;
}
.wb-posture-pill.is-warning {
  background: rgba(245, 158, 11, 0.16);
  border: 1px solid rgba(251, 191, 36, 0.45);
  color: #fde68a;
}
.wb-posture-pill.is-critical {
  background: rgba(239, 68, 68, 0.24);
  border: 1px solid rgba(255, 77, 90, 0.72);
  color: #fecdd3;
  box-shadow: 0 0 14px rgba(239, 68, 68, 0.45);
}
.wb-unit-select {
  height: 27px;
  max-width: 185px;
  padding: 0 8px;
  border-radius: 5px;
  border: 1px solid rgba(56, 189, 248, 0.3);
  background: rgba(6, 16, 35, 0.85);
  color: #e0f2fe;
  font-size: 11.5px;
  outline: none;
}
.wb-topbar__center {
  position: relative;
  height: 48px;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
}
.wb-crest-svg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  pointer-events: none;
}
.wb-brand-title {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 0 24px;
}
.wb-brand-flame {
  width: 20px;
  height: 20px;
  color: #fb923c;
  filter: drop-shadow(0 0 8px rgba(251, 146, 60, 0.6));
  flex-shrink: 0;
}
.wb-brand-title h1 {
  margin: 0;
  font-size: clamp(15px, 1.35vw, 20px);
  font-weight: 700;
  letter-spacing: 0.08em;
  background: linear-gradient(180deg, #ffffff 0%, #bae6fd 100%);
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
  white-space: nowrap;
}
.wb-scan-line {
  position: absolute;
  bottom: 2px;
  left: 14%;
  width: 22%;
  height: 2px;
  border-radius: 999px;
  background: linear-gradient(90deg, transparent, #38bdf8, transparent);
  animation: wb-sweep 4.5s ease-in-out infinite;
}
@keyframes wb-sweep {
  0%,
  100% {
    transform: translateX(0);
    opacity: 0.4;
  }
  50% {
    transform: translateX(225%);
    opacity: 1;
  }
}
.wb-clock {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  line-height: 1.15;
  padding-right: 4px;
}
.wb-clock strong {
  font-size: 17px;
  font-weight: 700;
  color: #7dd3fc;
  letter-spacing: 0.04em;
}
.wb-clock small {
  font-size: 10.5px;
  color: #7e98ba;
}
.wb-toolbar {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex-wrap: wrap;
}
.wb-tbtn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 28px;
  padding: 0 8px;
  border-radius: 5px;
  border: 1px solid rgba(56, 189, 248, 0.24);
  background: rgba(8, 20, 42, 0.84);
  color: #b7cae3;
  font-size: 11.5px;
  cursor: pointer;
  white-space: nowrap;
  transition: all 0.15s ease;
}
.wb-tbtn svg {
  width: 13px;
  height: 13px;
}
.wb-tbtn:hover:not(:disabled) {
  border-color: #38bdf8;
  color: #f8fafc;
}
.wb-tbtn.active {
  border-color: rgba(56, 189, 248, 0.72);
  background: rgba(14, 165, 233, 0.22);
  color: #7dd3fc;
}
.wb-tbtn--exit {
  border-color: rgba(148, 163, 184, 0.3);
  background: rgba(15, 23, 42, 0.65);
}
.wb-tbtn:disabled {
  opacity: 0.55;
  cursor: wait;
}
.is-spin {
  animation: wb-spin 0.9s linear infinite;
}
@keyframes wb-spin {
  to {
    transform: rotate(360deg);
  }
}

/* ---------- EMERGENCY TICKER ---------- */
.wb-ticker {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 5px 12px;
  border-radius: 6px;
  background: linear-gradient(90deg, rgba(153, 27, 27, 0.45), rgba(69, 10, 20, 0.72), rgba(153, 27, 27, 0.35));
  border: 1px solid rgba(255, 77, 90, 0.62);
  box-shadow: 0 0 18px rgba(239, 68, 68, 0.22);
}
.wb-ticker__badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 8px;
  border-radius: 4px;
  background: #ef4444;
  color: #fff;
  font-size: 11.5px;
  font-weight: 700;
  white-space: nowrap;
}
.wb-ticker__badge svg {
  width: 13px;
  height: 13px;
}
.wb-ticker__body {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: #fecdd3;
  overflow: hidden;
}
.wb-ticker__body strong {
  color: #fff;
  white-space: nowrap;
}
.wb-ticker__body span {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-ticker__body small {
  color: #fda4af;
  white-space: nowrap;
}
.wb-ticker__body time {
  margin-left: auto;
  color: #fef08a;
  font-weight: 700;
  white-space: nowrap;
}
.wb-ticker__ops {
  display: inline-flex;
  gap: 6px;
  flex-shrink: 0;
}
.wb-ticker__ops button {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 3px 9px;
  border-radius: 4px;
  border: 1px solid rgba(254, 202, 202, 0.45);
  background: rgba(15, 23, 42, 0.65);
  color: #fff;
  font-size: 11px;
  cursor: pointer;
}
.wb-ticker__ops button.is-ack {
  border-color: rgba(52, 211, 153, 0.7);
  background: rgba(16, 185, 129, 0.35);
}
.wb-ticker__ops button svg {
  width: 12px;
  height: 12px;
}
.wb-error-bar {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 5px 12px;
  border-radius: 6px;
  background: rgba(127, 29, 29, 0.4);
  border: 1px solid rgba(248, 113, 113, 0.5);
  color: #fecaca;
  font-size: 12px;
}
.wb-error-bar button {
  padding: 2px 8px;
  border-radius: 4px;
  border: 1px solid rgba(254, 202, 202, 0.45);
  background: transparent;
  color: #fff;
  font-size: 11px;
  cursor: pointer;
}

/* ---------- 6-COLUMN KPI RIBBON ---------- */
.wb-kpi-ribbon {
  flex: 0 0 auto;
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 8px;
}
.wb-kpi {
  position: relative;
  text-align: left;
  padding: 8px 12px 7px;
  border-radius: 7px;
  border: 1px solid rgba(56, 189, 248, 0.2);
  background: linear-gradient(160deg, rgba(11, 26, 52, 0.88), rgba(6, 15, 32, 0.84));
  color: #e2e8f0;
  display: flex;
  flex-direction: column;
  gap: 2px;
  overflow: hidden;
  transition: border-color 0.16s ease, transform 0.16s ease;
}
button.wb-kpi {
  cursor: pointer;
}
button.wb-kpi:hover {
  border-color: rgba(56, 189, 248, 0.55);
}
.wb-kpi::before {
  content: '';
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  height: 2px;
  background: linear-gradient(90deg, transparent, #38bdf8, transparent);
}
.wb-kpi.is-emerald::before {
  background: linear-gradient(90deg, transparent, #10b981, transparent);
}
.wb-kpi.is-crimson {
  border-color: rgba(255, 77, 90, 0.55);
  background: linear-gradient(160deg, rgba(69, 14, 28, 0.72), rgba(8, 16, 34, 0.88));
}
.wb-kpi.is-crimson::before {
  background: linear-gradient(90deg, transparent, #ff4d5a, transparent);
}
.wb-kpi.is-amber::before {
  background: linear-gradient(90deg, transparent, #fbbf24, transparent);
}
.wb-kpi.is-indigo::before {
  background: linear-gradient(90deg, transparent, #818cf8, transparent);
}
.wb-kpi.is-teal::before {
  background: linear-gradient(90deg, transparent, #2dd4bf, transparent);
}
.wb-kpi__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 11px;
  color: #8ba5c6;
}
.wb-kpi__top svg {
  width: 14px;
  height: 14px;
  color: #38bdf8;
  opacity: 0.85;
}
.wb-kpi.is-emerald .wb-kpi__top svg {
  color: #34d399;
}
.wb-kpi.is-crimson .wb-kpi__top svg {
  color: #ff6b78;
}
.wb-kpi.is-amber .wb-kpi__top svg {
  color: #fbbf24;
}
.wb-kpi.is-indigo .wb-kpi__top svg {
  color: #a5b4fc;
}
.wb-kpi.is-teal .wb-kpi__top svg {
  color: #2dd4bf;
}
.wb-kpi strong {
  font-size: 22px;
  line-height: 1.15;
  font-weight: 700;
  color: #f8fafc;
}
.wb-kpi strong small {
  font-size: 12px;
  font-weight: 500;
  color: #8ba5c6;
  margin-left: 2px;
}
.wb-kpi.is-emerald strong {
  color: #34d399;
}
.wb-kpi.is-crimson strong {
  color: #ff6b78;
}
.wb-kpi.is-amber strong {
  color: #fbbf24;
}
.wb-kpi__sub {
  font-size: 10.5px;
  color: #7e98ba;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-kpi__bar {
  margin-top: 3px;
  height: 3px;
  border-radius: 999px;
  background: rgba(30, 52, 88, 0.8);
  overflow: hidden;
}
.wb-kpi__bar i {
  display: block;
  height: 100%;
  background: linear-gradient(90deg, #0ea5e9, #34d399);
}
.wb-kpi.is-indigo .wb-kpi__bar i {
  background: linear-gradient(90deg, #6366f1, #38bdf8);
}

/* ---------- 3-COLUMN TACTICAL GRID & HUD PANELS ---------- */
.wb-grid {
  flex: 1 1 auto;
  min-height: 0;
  display: grid;
  grid-template-columns: clamp(296px, 23.5vw, 392px) minmax(0, 1fr) clamp(296px, 23.5vw, 392px);
  gap: 10px;
}
.wb-col {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-height: 0;
}
.wb-panel {
  position: relative;
  padding: 10px 12px;
  border-radius: 8px;
  background: linear-gradient(180deg, rgba(10, 23, 47, 0.86), rgba(6, 15, 32, 0.82));
  border: 1px solid rgba(56, 189, 248, 0.2);
  box-shadow: inset 0 1px 0 rgba(125, 211, 252, 0.08);
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-height: 0;
}
.wb-panel--grow {
  flex: 1.25 1 0;
}
.wb-panel--medium {
  flex: 0.85 1 0;
}
.wb-panel--compact {
  flex: 0 0 auto;
}
.wb-panel--center {
  min-width: 0;
}
.wb-panel.is-alert-panel {
  border-color: rgba(255, 77, 90, 0.42);
}
/* 4-corner delicate HUD brackets */
.wb-corner {
  position: absolute;
  width: 9px;
  height: 9px;
  pointer-events: none;
  border-color: #38bdf8;
  border-style: solid;
  border-width: 0;
  opacity: 0.72;
}
.wb-panel.is-alert-panel > .wb-corner {
  border-color: #ff4d5a;
}
.wb-corner.tl {
  top: -1px;
  left: -1px;
  border-top-width: 2px;
  border-left-width: 2px;
  border-top-left-radius: 4px;
}
.wb-corner.tr {
  top: -1px;
  right: -1px;
  border-top-width: 2px;
  border-right-width: 2px;
  border-top-right-radius: 4px;
}
.wb-corner.bl {
  bottom: -1px;
  left: -1px;
  border-bottom-width: 2px;
  border-left-width: 2px;
  border-bottom-left-radius: 4px;
}
.wb-corner.br {
  bottom: -1px;
  right: -1px;
  border-bottom-width: 2px;
  border-right-width: 2px;
  border-bottom-right-radius: 4px;
}
.wb-phead {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-bottom: 6px;
  border-bottom: 1px solid rgba(56, 189, 248, 0.14);
}
.wb-phead strong {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-weight: 600;
  color: #f0f9ff;
}
.wb-phead strong svg {
  width: 14px;
  height: 14px;
  color: #38bdf8;
}
.wb-phead__meta {
  font-size: 11px;
  color: #7e98ba;
}
.wb-link-btn {
  border: 0;
  background: transparent;
  color: #38bdf8;
  font-size: 11px;
  cursor: pointer;
}
.wb-mini-tabs {
  display: inline-flex;
  border: 1px solid rgba(56, 189, 248, 0.22);
  border-radius: 4px;
  overflow: hidden;
  background: rgba(4, 12, 26, 0.68);
}
.wb-mini-tabs button {
  padding: 2px 7px;
  border: 0;
  background: transparent;
  color: #8ba5c6;
  font-size: 11px;
  cursor: pointer;
}
.wb-mini-tabs button.active {
  background: rgba(56, 189, 248, 0.22);
  color: #e0f2fe;
  font-weight: 600;
}

/* ---------- LEFT: DEVICE HEALTH DONUT ---------- */
.wb-health-body {
  display: flex;
  align-items: center;
  gap: 12px;
}
.wb-donut {
  position: relative;
  width: 96px;
  height: 96px;
  flex: 0 0 96px;
}
.wb-donut svg {
  display: block;
  width: 100%;
  height: 100%;
}
.wb-donut circle {
  transition: opacity 0.16s ease;
}
.wb-donut__center {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  pointer-events: none;
}
.wb-donut__center strong {
  font-size: 16px;
  font-weight: 700;
  color: #f8fafc;
}
.wb-donut__center small {
  font-size: 10px;
  color: #7e98ba;
}
.wb-donut-legend {
  flex: 1;
  min-width: 0;
  display: grid;
  gap: 5px;
}
.wb-legend-row {
  display: grid;
  grid-template-columns: 7px minmax(0, 1fr) auto 30px;
  align-items: center;
  gap: 6px;
  font-size: 11.5px;
  cursor: default;
}
.wb-legend-row i {
  width: 7px;
  height: 7px;
  border-radius: 50%;
}
.wb-legend-row span {
  color: #b7cae3;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-legend-row b {
  color: #f8fafc;
  font-weight: 600;
}
.wb-legend-row small {
  text-align: right;
  color: #6e88ab;
  font-size: 10.5px;
}
.wb-link-bars {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
  padding-top: 4px;
  border-top: 1px dashed rgba(56, 189, 248, 0.14);
}
.wb-link-bar {
  display: grid;
  gap: 4px;
}
.wb-link-bar__meta {
  display: flex;
  justify-content: space-between;
  font-size: 10.5px;
  color: #8ba5c6;
}
.wb-link-bar__meta b {
  color: #e0f2fe;
  font-weight: 600;
}

/* ---------- SHARED SCROLL & RANK BARS ---------- */
.wb-scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding-right: 3px;
  scrollbar-width: thin;
  scrollbar-color: rgba(56, 189, 248, 0.28) transparent;
}
.wb-rank-row {
  width: 100%;
  text-align: left;
  padding: 4px 6px;
  border-radius: 5px;
  border: 1px solid transparent;
  background: transparent;
  color: inherit;
  display: grid;
  gap: 4px;
}
.wb-rank-row--clickable {
  cursor: pointer;
}
.wb-rank-row--clickable:hover {
  background: rgba(56, 189, 248, 0.08);
  border-color: rgba(56, 189, 248, 0.24);
}
.wb-rank-row--clickable.active {
  background: rgba(56, 189, 248, 0.16);
  border-color: rgba(56, 189, 248, 0.55);
}
.wb-rank-row__meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: 11.5px;
}
.wb-rank-row__name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: #cbd5e1;
}
.wb-rank-row__nums {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex-shrink: 0;
}
.wb-rank-row__nums b {
  color: #f8fafc;
  font-weight: 600;
}
.wb-rank-row__nums small {
  color: #7e98ba;
  font-size: 10.5px;
}
.wb-rank-alarm {
  font-style: normal;
  padding: 0 5px;
  border-radius: 3px;
  background: rgba(255, 77, 90, 0.22);
  color: #ff8a93;
  font-size: 10px;
  font-weight: 600;
}
.wb-bar-track {
  height: 5px;
  border-radius: 999px;
  background: rgba(26, 44, 76, 0.85);
  overflow: hidden;
}
.wb-bar-fill {
  height: 100%;
  border-radius: inherit;
  transition: width 0.35s ease;
}
.wb-bar-fill.is-emerald {
  background: linear-gradient(90deg, #059669, #34d399);
}
.wb-bar-fill.is-cyan {
  background: linear-gradient(90deg, #0284c7, #38bdf8);
}
.wb-bar-fill.is-amber {
  background: linear-gradient(90deg, #d97706, #fbbf24);
}
.wb-bar-fill.is-crimson {
  background: linear-gradient(90deg, #dc2626, #ff4d5a);
}
.wb-bar-fill.is-indigo {
  background: linear-gradient(90deg, #4f46e5, #818cf8);
}

/* ---------- RIGHT: SLA GAUGE & DISTRIBUTIONS ---------- */
.wb-sla-top {
  display: grid;
  grid-template-columns: 118px minmax(0, 1fr);
  align-items: center;
  gap: 8px;
}
.wb-arc {
  position: relative;
  width: 118px;
  height: 70px;
}
.wb-arc svg {
  display: block;
  width: 100%;
  height: 100%;
}
.wb-arc__val {
  position: absolute;
  inset: auto 0 2px;
  display: flex;
  flex-direction: column;
  align-items: center;
  line-height: 1.15;
}
.wb-arc__val strong {
  font-size: 16px;
  font-weight: 700;
}
.wb-arc__val small {
  font-size: 10px;
  color: #7e98ba;
}
.wb-sla-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 5px;
}
.wb-sla-grid > div {
  padding: 4px 6px;
  border-radius: 5px;
  background: rgba(5, 14, 30, 0.72);
  border: 1px solid rgba(56, 189, 248, 0.12);
  display: grid;
  gap: 1px;
}
.wb-sla-grid span {
  font-size: 10px;
  color: #7e98ba;
}
.wb-sla-grid strong {
  font-size: 12.5px;
  color: #f0f9ff;
}
.wb-subtab-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding-top: 2px;
}
.wb-subtab-head small {
  font-size: 10.5px;
  color: #7e98ba;
}
.wb-compact-list {
  display: grid;
  gap: 4px;
  max-height: 116px;
  overflow-y: auto;
}
.wb-fa-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 6px;
  border-radius: 5px;
  background: rgba(5, 14, 30, 0.55);
  font-size: 11.5px;
}
.wb-fa-row span {
  color: #cbd5e1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-fa-row strong {
  color: #fbbf24;
  white-space: nowrap;
}
.wb-fa-row small {
  color: #7e98ba;
  font-weight: 400;
}

/* ---------- RIGHT: HAZARD CLOSURE ---------- */
.wb-hazard-strip {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 5px;
}
.wb-hazard-strip span {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 4px 6px;
  border-radius: 5px;
  background: rgba(5, 14, 30, 0.72);
  border: 1px solid rgba(56, 189, 248, 0.14);
  font-size: 10.5px;
  color: #8ba5c6;
}
.wb-hazard-strip b {
  font-size: 12.5px;
  color: #f8fafc;
}
.wb-hazard-strip .is-pend b {
  color: #fbbf24;
}
.wb-hazard-strip .is-proc b {
  color: #38bdf8;
}
.wb-hazard-strip .is-chk b {
  color: #a5b4fc;
}
.wb-hazard-strip .is-done b {
  color: #34d399;
}
.wb-hazard-card {
  width: 100%;
  text-align: left;
  padding: 7px 9px;
  border-radius: 6px;
  border: 1px solid rgba(56, 189, 248, 0.16);
  background: rgba(5, 14, 30, 0.72);
  color: inherit;
  cursor: pointer;
  display: grid;
  gap: 4px;
}
.wb-hazard-card:hover {
  border-color: rgba(56, 189, 248, 0.48);
}
.wb-hazard-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}
.wb-hazard-card__head strong {
  font-size: 12px;
  color: #f1f5f9;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-hazard-card__tags {
  display: inline-flex;
  gap: 4px;
  flex-shrink: 0;
}
.wb-sev-pill,
.wb-act-pill {
  padding: 1px 5px;
  border-radius: 3px;
  font-size: 10px;
  font-weight: 600;
}
.wb-sev-pill.tone-critical {
  background: rgba(255, 77, 90, 0.24);
  color: #ff8a93;
}
.wb-sev-pill.tone-danger {
  background: rgba(251, 146, 60, 0.22);
  color: #fdba74;
}
.wb-sev-pill.tone-warning {
  background: rgba(251, 191, 36, 0.2);
  color: #fde047;
}
.wb-sev-pill.tone-info,
.wb-sev-pill.tone-neutral {
  background: rgba(56, 189, 248, 0.16);
  color: #7dd3fc;
}
.wb-act-pill {
  background: rgba(148, 163, 184, 0.16);
  color: #cbd5e1;
}
.wb-hazard-card p {
  margin: 0;
  font-size: 11px;
  color: #9bb4d4;
  line-height: 1.4;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.wb-empty {
  margin: 0;
  padding: 16px 8px;
  text-align: center;
  color: #6e88ab;
  font-size: 11.5px;
}
.wb-empty.is-tight {
  padding: 10px 4px;
}

/* ---------- FULLSCREEN-SAFE QUICK DISPOSITION MODAL ---------- */
.wb-modal {
  position: fixed;
  inset: 0;
  z-index: 60;
  background: rgba(2, 8, 20, 0.78);
  backdrop-filter: blur(5px);
  display: grid;
  place-items: center;
  padding: 16px;
}
.wb-modal__box {
  width: min(520px, 100%);
  border-radius: 10px;
  background: #0a172e;
  border: 1px solid rgba(56, 189, 248, 0.45);
  box-shadow: 0 24px 60px rgba(0, 0, 0, 0.78);
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.wb-modal__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 16px;
  border-bottom: 1px solid rgba(56, 189, 248, 0.18);
}
.wb-modal__head strong {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 14px;
  color: #f0f9ff;
}
.wb-modal__head strong svg {
  width: 16px;
  height: 16px;
  color: #38bdf8;
}
.wb-modal__close {
  border: 0;
  background: transparent;
  color: #94a3b8;
  cursor: pointer;
  display: grid;
  place-items: center;
}
.wb-modal__body {
  padding: 14px 16px;
  display: grid;
  gap: 12px;
  max-height: 70dvh;
  overflow-y: auto;
}
.wb-modal__alarm-meta {
  padding: 8px 10px;
  border-radius: 6px;
  background: rgba(5, 14, 30, 0.8);
  border: 1px solid rgba(56, 189, 248, 0.18);
  display: grid;
  gap: 2px;
}
.wb-modal__alarm-meta span {
  font-size: 12px;
  font-weight: 600;
  color: #7dd3fc;
}
.wb-modal__alarm-meta small {
  font-size: 11.5px;
  color: #cbd5e1;
}
.wb-modal__error {
  margin: 0;
  padding: 7px 10px;
  border-radius: 5px;
  background: rgba(239, 68, 68, 0.18);
  border: 1px solid rgba(255, 77, 90, 0.5);
  color: #fecaca;
  font-size: 12px;
}
.wb-field {
  display: grid;
  gap: 5px;
}
.wb-field label {
  font-size: 12px;
  color: #9bb4d4;
}
.wb-radio-pills {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.wb-radio-pills button {
  padding: 5px 11px;
  border-radius: 5px;
  border: 1px solid rgba(56, 189, 248, 0.25);
  background: rgba(5, 14, 30, 0.75);
  color: #cbd5e1;
  font-size: 12px;
  cursor: pointer;
}
.wb-radio-pills button.active {
  border-color: #38bdf8;
  background: rgba(56, 189, 248, 0.24);
  color: #fff;
  font-weight: 600;
}
.wb-radio-pills button.is-fire.active {
  border-color: #ff4d5a;
  background: rgba(239, 68, 68, 0.28);
  color: #fecdd3;
}
.wb-modal-input {
  width: 100%;
  padding: 7px 10px;
  border-radius: 6px;
  border: 1px solid rgba(56, 189, 248, 0.26);
  background: rgba(4, 12, 26, 0.88);
  color: #f1f5f9;
  font-size: 12.5px;
  outline: none;
  box-sizing: border-box;
}
.wb-modal-input:focus {
  border-color: #38bdf8;
}
.wb-check-row {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: 12px;
  color: #cbd5e1;
  cursor: pointer;
}
.wb-modal__foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  padding: 10px 16px;
  border-top: 1px solid rgba(56, 189, 248, 0.16);
}
.wb-modal__submit {
  padding: 5px 14px;
  border-radius: 5px;
  border: 1px solid rgba(56, 189, 248, 0.7);
  background: linear-gradient(180deg, #0ea5e9, #0284c7);
  color: #fff;
  font-size: 12px;
  font-weight: 600;
  cursor: pointer;
}
.wb-modal__submit:disabled {
  opacity: 0.55;
  cursor: wait;
}

/* ---------- RESPONSIVE FALLBACK (< 1280px / MOBILE) ---------- */
@media (max-width: 1360px) {
  .wb-tbtn span {
    display: none;
  }
  .wb-topbar {
    grid-template-columns: auto minmax(280px, 1fr) auto;
  }
}
@media (max-width: 1180px) {
  .wb-root {
    height: auto;
    min-height: 100dvh;
    overflow-y: auto;
  }
  .wb-topbar {
    grid-template-columns: 1fr;
    gap: 6px;
  }
  .wb-topbar__center {
    order: -1;
  }
  .wb-topbar__wing,
  .wb-topbar__wing--right {
    justify-content: space-between;
    flex-wrap: wrap;
  }
  .wb-kpi-ribbon {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
  .wb-grid {
    grid-template-columns: 1fr;
  }
  .wb-panel--center {
    order: -1;
  }
  .wb-scroll,
  .wb-panel--grow :deep(.wb-queue__list) {
    max-height: 320px;
  }
}
@media (max-width: 640px) {
  .wb-kpi-ribbon {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .wb-ticker {
    flex-direction: column;
    align-items: flex-start;
  }
}
</style>
