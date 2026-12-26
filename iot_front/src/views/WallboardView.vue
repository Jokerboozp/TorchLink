<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  AlertTriangle,
  ArrowLeft,
  BellRing,
  Building2,
  MapPin,
  Maximize2,
  Minimize2,
  RefreshCw,
  ShieldCheck,
  Video,
  Volume2,
  VolumeX
} from '@lucide/vue'
import { api, apiBlob, formatTime, isAbort } from '../api'
import { alarmLevels, alarmStatuses, alarmType, label, rootCauseCategories } from '../labels'
import { can, permissionState } from '../permissions'
import { useListLoader } from '../composables/useListLoader'
import { useRealtime } from '../composables/useRealtime'
import AlarmLinkedCameras from '../components/AlarmLinkedCameras.vue'

const emit = defineEmits(['navigate'])

const rootEl = ref(null)
const isFullscreen = ref(false)
const autoPopup = ref(true)
const soundEnabled = ref(true)
const centerTab = ref('video') // 'video' | 'floorplan'
const nowText = ref('')
let clockTimer = 0

const loading = ref(false)
const dashboard = ref(null)
const activeAlarms = ref([])
const compliance = ref(null)
const topHazards = ref([])
const focusAlarmId = ref('')

const planUrl = ref('')
const floorMonitor = ref(null)
const planLoader = useListLoader()
let lastAlertedAlarmId = ''

const camerasEnabled = computed(() => permissionState.menuEnabled('cameras'))
const focusAlarm = computed(
  () => activeAlarms.value.find(a => a.alarmId === focusAlarmId.value) || activeAlarms.value[0] || null
)

const onlineRate = computed(() => {
  const total = Number(dashboard.value?.summary?.totalDevices || 0)
  const online = Number(dashboard.value?.summary?.onlineDevices || 0) + Number(dashboard.value?.summary?.alarmDevices || 0)
  if (!total) return '—'
  return ((online / total) * 100).toFixed(1) + '%'
})

const criticalCount = computed(
  () => activeAlarms.value.filter(a => String(a.alarmLevel || '').toUpperCase() === 'CRITICAL').length
)

const slaRate = computed(() => {
  const rate = compliance.value?.sla?.within3MinRate
  if (rate == null || !compliance.value?.totalAlarms) return '—'
  return (Number(rate) * 100).toFixed(1) + '%'
})

const trendPoints = computed(() => {
  const list = dashboard.value?.trend || []
  if (list.length < 2) return ''
  const maxVal = Math.max(1, ...list.map(d => Number(d.count || d.total || 0)))
  return list
    .map((d, idx) => {
      const x = 12 + (idx * 296) / Math.max(1, list.length - 1)
      const val = Number(d.count || d.total || 0)
      const y = 84 - (val / maxVal) * 68
      return `${x.toFixed(1)},${y.toFixed(1)}`
    })
    .join(' ')
})

const rootCauseRows = computed(() => {
  const counts = compliance.value?.rootCauseCounts || {}
  return Object.entries(counts)
    .map(([code, count]) => ({ code, label: rootCauseCategories[code] || code, count: Number(count) }))
    .sort((a, b) => b.count - a.count)
    .slice(0, 5)
})

function updateClock() {
  nowText.value = new Date().toLocaleString('zh-CN', { hour12: false })
}

function playAlertTone() {
  if (!soundEnabled.value || typeof window === 'undefined') return
  try {
    const AudioCtx = window.AudioContext || window.webkitAudioContext
    if (!AudioCtx) return
    const ctx = new AudioCtx()
    const osc = ctx.createOscillator()
    const gain = ctx.createGain()
    osc.type = 'triangle'
    osc.frequency.setValueAtTime(880, ctx.currentTime)
    osc.frequency.setValueAtTime(660, ctx.currentTime + 0.16)
    gain.gain.setValueAtTime(0.08, ctx.currentTime)
    gain.gain.exponentialRampToValueAtTime(0.001, ctx.currentTime + 0.45)
    osc.connect(gain)
    gain.connect(ctx.destination)
    osc.start()
    osc.stop(ctx.currentTime + 0.45)
  } catch {
    /* Audio playback may be blocked prior to user interaction. */
  }
}

function releasePlan() {
  planLoader.cancel()
  if (planUrl.value) URL.revokeObjectURL(planUrl.value)
  planUrl.value = ''
  floorMonitor.value = null
}

async function loadFocusFloor(alarm) {
  releasePlan()
  const floorId = alarm?.location?.floorId
  if (!floorId) return
  try {
    const result = await planLoader.run(async signal => {
      const mon = await api(`/api/v1/sites/floors/${encodeURIComponent(floorId)}/monitor`, { signal })
      if (!mon?.floor?.hasPlan) return { mon, blob: null }
      const blob = await apiBlob(`/api/v1/sites/floors/${encodeURIComponent(floorId)}/plan`, { signal })
      return { mon, blob }
    })
    if (!result) return
    floorMonitor.value = result.mon
    if (result.blob) planUrl.value = URL.createObjectURL(result.blob)
  } catch (e) {
    if (!isAbort(e)) releasePlan()
  }
}

async function loadAll() {
  loading.value = true
  try {
    const canInspect = can('menu:inspection')
    const [dash, alarmsRes, comp, repList] = await Promise.all([
      api('/api/v1/dashboard?days=7').catch(() => null),
      api('/api/v1/alarms?status=ACTIVE&page=1&pageSize=25').catch(() => ({ items: [] })),
      api('/api/v1/reports/fire-compliance').catch(() => null),
      canInspect ? api('/api/v1/ai/health-inspection/reports?page=1&pageSize=1').catch(() => null) : Promise.resolve(null)
    ])
    if (dash) dashboard.value = dash
    const list = alarmsRes?.items || []
    activeAlarms.value = list
    if (comp) compliance.value = comp

    if (list.length) {
      const newest = list[0]
      if (!focusAlarmId.value || !list.some(a => a.alarmId === focusAlarmId.value)) {
        focusAlarmId.value = newest.alarmId
      } else if (
        autoPopup.value &&
        newest.alarmId !== lastAlertedAlarmId &&
        ['CRITICAL', 'HIGH'].includes(String(newest.alarmLevel || '').toUpperCase())
      ) {
        focusAlarmId.value = newest.alarmId
        if (camerasEnabled.value) centerTab.value = 'video'
        playAlertTone()
      }
      lastAlertedAlarmId = newest.alarmId
    } else {
      focusAlarmId.value = ''
    }

    const latestId = comp?.hazards?.reportId || repList?.items?.[0]?.reportId
    if (canInspect && latestId) {
      const rep = await api(`/api/v1/ai/health-inspection/reports/${encodeURIComponent(latestId)}?limit=50&offset=0`).catch(
        () => null
      )
      topHazards.value = (rep?.items || [])
        .filter(it => {
          const sev = String(it.severity || '').toUpperCase()
          const st = it.actions?.at(-1)?.status || 'pending'
          return sev !== 'INFO' && st !== 'resolved'
        })
        .slice(0, 5)
    }
  } finally {
    loading.value = false
  }
}

watch(
  () => focusAlarm.value?.alarmId,
  () => {
    void loadFocusFloor(focusAlarm.value)
  }
)

function toggleFullscreen() {
  const el = rootEl.value || document.documentElement
  if (document.fullscreenElement) {
    void document.exitFullscreen().catch(() => {})
  } else {
    void el.requestFullscreen?.().catch(() => {})
  }
}

function onFullscreenChange() {
  isFullscreen.value = Boolean(document.fullscreenElement)
}

useRealtime(['alarm', 'state', 'refresh'], () => void loadAll(), { debounce: 400 })

onMounted(() => {
  updateClock()
  clockTimer = window.setInterval(updateClock, 1000)
  document.addEventListener('fullscreenchange', onFullscreenChange)
  void loadAll()
})

onBeforeUnmount(() => {
  window.clearInterval(clockTimer)
  document.removeEventListener('fullscreenchange', onFullscreenChange)
  releasePlan()
})
</script>

<template>
  <div ref="rootEl" class="wallboard">
    <header class="wb-header">
      <div class="wb-brand">
        <ShieldCheck class="wb-brand__icon" />
        <div>
          <h1>消控室值守态势大屏</h1>
          <small>{{ nowText }}</small>
        </div>
      </div>

      <div class="wb-kpis">
        <div class="wb-kpi">
          <span>设备在线率</span>
          <strong class="is-ok">{{ onlineRate }}</strong>
        </div>
        <div class="wb-kpi">
          <span>当前活动告警</span>
          <strong :class="{ 'is-warn': activeAlarms.length > 0 }">{{ activeAlarms.length }}</strong>
        </div>
        <div class="wb-kpi">
          <span>紧急火警</span>
          <strong :class="{ 'is-danger': criticalCount > 0 }">{{ criticalCount }}</strong>
        </div>
        <div class="wb-kpi">
          <span>本月 3 分钟 SLA</span>
          <strong class="is-primary">{{ slaRate }}</strong>
        </div>
      </div>

      <div class="wb-actions">
        <button type="button" class="wb-btn" :class="{ active: autoPopup }" @click="autoPopup = !autoPopup">
          <BellRing />{{ autoPopup ? '自动弹屏开' : '自动弹屏关' }}
        </button>
        <button type="button" class="wb-btn" :class="{ active: soundEnabled }" @click="soundEnabled = !soundEnabled">
          <Volume2 v-if="soundEnabled" /><VolumeX v-else />{{ soundEnabled ? '声光开' : '静音' }}
        </button>
        <button type="button" class="wb-btn" @click="loadAll"><RefreshCw />刷新</button>
        <button type="button" class="wb-btn" @click="toggleFullscreen">
          <Minimize2 v-if="isFullscreen" /><Maximize2 v-else />{{ isFullscreen ? '退出全屏' : '全屏' }}
        </button>
        <button type="button" class="wb-btn wb-btn--ghost" @click="emit('navigate', 'dashboard')">
          <ArrowLeft />返回后台
        </button>
      </div>
    </header>

    <main class="wb-grid">
      <section class="wb-col">
        <div class="wb-panel">
          <header class="wb-panel__head">
            <strong><AlertTriangle />实时活动告警（{{ activeAlarms.length }}）</strong>
            <button type="button" class="wb-link" @click="emit('navigate', 'alarms')">全部告警</button>
          </header>
          <div class="wb-scroll">
            <p v-if="!activeAlarms.length" class="wb-empty">当前无未处理活动告警，系统运行平稳。</p>
            <button
              v-for="item in activeAlarms"
              :key="item.alarmId"
              type="button"
              class="wb-alarm-item"
              :class="{
                active: focusAlarm?.alarmId === item.alarmId,
                critical: String(item.alarmLevel || '').toUpperCase() === 'CRITICAL'
              }"
              @click="focusAlarmId = item.alarmId"
            >
              <div class="wb-alarm-item__top">
                <span class="wb-level">{{ label(alarmLevels, item.alarmLevel, item.alarmLevel) }}</span>
                <strong>{{ item.deviceName || item.deviceId }}</strong>
                <time>{{ formatTime(item.lastTriggeredAt) }}</time>
              </div>
              <p>{{ alarmType(item.alarmType) }} · {{ item.content || '—' }}</p>
              <small v-if="item.location">
                {{ [item.location.unitName, item.location.buildingName, item.location.floorName].filter(Boolean).join(' / ') }}
              </small>
            </button>
          </div>
        </div>

        <div class="wb-panel wb-panel--compact">
          <header class="wb-panel__head">
            <strong><Building2 />单位在线率态势</strong>
          </header>
          <div class="wb-scroll">
            <p v-if="!compliance?.unitOnlineRanks?.length" class="wb-empty">暂无单位在线统计。</p>
            <div v-for="u in (compliance?.unitOnlineRanks || []).slice(0, 6)" :key="u.unitId" class="wb-bar-row">
              <div class="wb-bar-row__meta">
                <span>{{ u.unitName }}</span>
                <small>{{ u.onlineCount }}/{{ u.totalDevices }} ({{ (u.onlineRate * 100).toFixed(0) }}%)</small>
              </div>
              <div class="wb-bar-track"><div class="wb-bar-fill" :style="{ width: `${Math.round(u.onlineRate * 100)}%` }" /></div>
            </div>
          </div>
        </div>
      </section>

      <section class="wb-center wb-panel">
        <header class="wb-panel__head">
          <div class="wb-focus-title">
            <strong>{{ focusAlarm ? `焦点告警：${focusAlarm.deviceName || focusAlarm.deviceId}` : '现场联动态势主屏' }}</strong>
            <small v-if="focusAlarm">
              {{ alarmType(focusAlarm.alarmType) }} · {{ label(alarmStatuses, focusAlarm.status) }} ·
              {{ formatTime(focusAlarm.lastTriggeredAt) }}
            </small>
          </div>
          <div class="wb-switch-tabs">
            <button v-if="camerasEnabled" type="button" :class="{ active: centerTab === 'video' }" @click="centerTab = 'video'">
              <Video />联动视频
            </button>
            <button type="button" :class="{ active: centerTab === 'floorplan' }" @click="centerTab = 'floorplan'">
              <MapPin />平面定位
            </button>
            <button
              v-if="focusAlarm"
              type="button"
              class="wb-link"
              @click="emit('navigate', 'alarms', { alarmId: focusAlarm.alarmId })"
            >
              立即处置
            </button>
          </div>
        </header>

        <div class="wb-center__body">
          <div v-if="!focusAlarm" class="wb-idle">
            <ShieldCheck class="wb-idle__icon" />
            <p>所有监测点位正常，出现告警时将自动切换现场平面定位与联动视频画面。</p>
          </div>
          <template v-else-if="centerTab === 'video' && camerasEnabled">
            <AlarmLinkedCameras :alarm="focusAlarm" :auto-play="true" />
          </template>
          <template v-else>
            <div v-if="planUrl" class="wb-plan-stage">
              <img :src="planUrl" alt="告警楼层平面图" />
              <span
                v-for="pt in (floorMonitor?.points || []).filter(p => p.x != null && p.y != null)"
                :key="pt.id"
                class="wb-plan-dot"
                :class="{
                  'is-focus': pt.deviceId === focusAlarm.deviceId,
                  'is-alarm': pt.businessStatus === 'ALARM',
                  'is-online': pt.businessStatus === 'ONLINE'
                }"
                :style="{ left: `${pt.x * 100}%`, top: `${pt.y * 100}%` }"
                :title="pt.name || pt.deviceName || pt.deviceId"
              />
            </div>
            <p v-else class="wb-empty">当前焦点告警所在楼层未上传平面图，可切换至「联动视频」查看实时画面。</p>
          </template>
        </div>
      </section>

      <section class="wb-col">
        <div class="wb-panel wb-panel--compact">
          <header class="wb-panel__head">
            <strong>近 7 天告警趋势</strong>
          </header>
          <svg v-if="trendPoints" viewBox="0 0 320 96" class="wb-trend-svg" role="img" aria-label="近 7 天告警趋势">
            <polyline :points="trendPoints" fill="none" stroke="#38bdf8" stroke-width="2.5" stroke-linejoin="round" />
          </svg>
          <p v-else class="wb-empty">暂无近 7 天告警趋势数据。</p>
        </div>

        <div class="wb-panel wb-panel--compact">
          <header class="wb-panel__head">
            <strong>本月核实与根因分布</strong>
          </header>
          <div v-if="compliance" class="wb-mini-stats">
            <div><span>误报率</span><strong>{{ (Number(compliance.disposition?.falseAlarmRate || 0) * 100).toFixed(1) }}%</strong></div>
            <div><span>已核实</span><strong>{{ compliance.disposition?.verified || 0 }} 条</strong></div>
            <div><span>隐患闭环</span><strong>{{ (Number(compliance.hazards?.closureRate || 0) * 100).toFixed(0) }}%</strong></div>
          </div>
          <ul v-if="rootCauseRows.length" class="wb-list">
            <li v-for="rc in rootCauseRows" :key="rc.code">
              <span>{{ rc.label }}</span>
              <strong>{{ rc.count }}</strong>
            </li>
          </ul>
          <p v-else class="wb-empty">本月暂无已沉淀真实根因记录。</p>
        </div>

        <div class="wb-panel">
          <header class="wb-panel__head">
            <strong>待整改高风险隐患 Top 5</strong>
            <button v-if="can('menu:hazards')" type="button" class="wb-link" @click="emit('navigate', 'hazards')">整改跟踪</button>
          </header>
          <div class="wb-scroll">
            <p v-if="!topHazards.length" class="wb-empty">当前无待整改高风险隐患。</p>
            <div v-for="h in topHazards" :key="h.deviceId" class="wb-hazard-item">
              <div class="wb-hazard-item__head">
                <strong>{{ h.deviceName || h.deviceId }}</strong>
                <span class="wb-sev">{{ h.severity }}</span>
              </div>
              <p>{{ (h.findings || []).join('；') || '待现场复核' }}</p>
            </div>
          </div>
        </div>
      </section>
    </main>
  </div>
</template>

<style scoped>
.wallboard {
  min-height: 100vh;
  background: #0b1220;
  color: #e2e8f0;
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 14px 16px;
  box-sizing: border-box;
}
.wb-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  padding: 10px 14px;
  background: #111c32;
  border: 1px solid #1e293b;
  border-radius: 10px;
}
.wb-brand {
  display: flex;
  align-items: center;
  gap: 10px;
}
.wb-brand__icon {
  width: 28px;
  height: 28px;
  color: #38bdf8;
}
.wb-brand h1 {
  margin: 0;
  font-size: 18px;
  font-weight: 700;
  color: #f8fafc;
}
.wb-brand small {
  color: #94a3b8;
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}
.wb-kpis {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
}
.wb-kpi {
  min-width: 112px;
  padding: 6px 12px;
  border-radius: 8px;
  background: #0f172a;
  border: 1px solid #1e293b;
  display: grid;
  gap: 2px;
}
.wb-kpi span {
  font-size: 11px;
  color: #94a3b8;
}
.wb-kpi strong {
  font-size: 20px;
  font-variant-numeric: tabular-nums;
  color: #f8fafc;
}
.wb-kpi strong.is-ok {
  color: #34d399;
}
.wb-kpi strong.is-warn {
  color: #fbbf24;
}
.wb-kpi strong.is-danger {
  color: #f87171;
}
.wb-kpi strong.is-primary {
  color: #38bdf8;
}
.wb-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.wb-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 6px 10px;
  border-radius: 6px;
  border: 1px solid #334155;
  background: #1e293b;
  color: #e2e8f0;
  font-size: 12px;
  cursor: pointer;
}
.wb-btn svg {
  width: 14px;
  height: 14px;
}
.wb-btn.active {
  border-color: #38bdf8;
  background: rgba(56, 189, 248, 0.16);
  color: #7dd3fc;
}
.wb-btn--ghost {
  background: transparent;
}
.wb-grid {
  flex: 1 1 auto;
  min-height: 0;
  display: grid;
  grid-template-columns: 320px minmax(0, 1fr) 320px;
  gap: 12px;
}
.wb-col {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-height: 0;
}
.wb-panel {
  background: #111c32;
  border: 1px solid #1e293b;
  border-radius: 10px;
  padding: 12px;
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-height: 0;
  flex: 1 1 auto;
}
.wb-panel--compact {
  flex: 0 0 auto;
}
.wb-panel__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  border-bottom: 1px solid #1e293b;
  padding-bottom: 8px;
}
.wb-panel__head strong {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 14px;
  color: #f8fafc;
}
.wb-panel__head strong svg {
  width: 15px;
  height: 15px;
  color: #38bdf8;
}
.wb-link {
  border: 0;
  background: none;
  color: #38bdf8;
  font-size: 12px;
  cursor: pointer;
}
.wb-scroll {
  overflow-y: auto;
  display: grid;
  gap: 8px;
  align-content: start;
  max-height: 360px;
}
.wb-alarm-item {
  width: 100%;
  text-align: left;
  padding: 9px 10px;
  border-radius: 8px;
  border: 1px solid #1e293b;
  border-left: 3px solid #f59e0b;
  background: #0f172a;
  color: #e2e8f0;
  cursor: pointer;
  display: grid;
  gap: 4px;
}
.wb-alarm-item.critical {
  border-left-color: #ef4444;
}
.wb-alarm-item.active {
  border-color: #38bdf8;
  background: rgba(56, 189, 248, 0.12);
}
.wb-alarm-item__top {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
}
.wb-alarm-item__top strong {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-alarm-item__top time {
  color: #94a3b8;
  font-size: 11px;
}
.wb-level {
  padding: 1px 6px;
  border-radius: 999px;
  background: rgba(239, 68, 68, 0.2);
  color: #fca5a5;
  font-size: 11px;
}
.wb-alarm-item p,
.wb-alarm-item small {
  margin: 0;
  font-size: 12px;
  color: #cbd5e1;
}
.wb-alarm-item small {
  color: #94a3b8;
}
.wb-bar-row {
  display: grid;
  gap: 4px;
}
.wb-bar-row__meta {
  display: flex;
  justify-content: space-between;
  font-size: 12px;
}
.wb-bar-track {
  height: 6px;
  border-radius: 999px;
  background: #1e293b;
  overflow: hidden;
}
.wb-bar-fill {
  height: 100%;
  background: linear-gradient(90deg, #0ea5e9, #34d399);
}
.wb-focus-title {
  display: grid;
  gap: 2px;
}
.wb-focus-title small {
  color: #94a3b8;
  font-size: 12px;
}
.wb-switch-tabs {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.wb-switch-tabs > button:not(.wb-link) {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 4px 10px;
  border-radius: 6px;
  border: 1px solid #334155;
  background: #0f172a;
  color: #cbd5e1;
  font-size: 12px;
  cursor: pointer;
}
.wb-switch-tabs > button svg {
  width: 13px;
  height: 13px;
}
.wb-switch-tabs > button.active {
  border-color: #38bdf8;
  background: rgba(56, 189, 248, 0.18);
  color: #7dd3fc;
}
.wb-center__body {
  flex: 1 1 auto;
  min-height: 360px;
  overflow: auto;
}
.wb-idle {
  height: 100%;
  min-height: 340px;
  display: grid;
  place-items: center;
  text-align: center;
  color: #94a3b8;
  gap: 8px;
}
.wb-idle__icon {
  width: 48px;
  height: 48px;
  color: #34d399;
}
.wb-plan-stage {
  position: relative;
  width: 100%;
  border-radius: 8px;
  overflow: hidden;
  border: 1px solid #1e293b;
}
.wb-plan-stage img {
  display: block;
  width: 100%;
  height: auto;
}
.wb-plan-dot {
  position: absolute;
  width: 14px;
  height: 14px;
  border-radius: 50%;
  transform: translate(-50%, -50%);
  border: 2px solid #fff;
  background: #64748b;
}
.wb-plan-dot.is-online {
  background: #22c55e;
}
.wb-plan-dot.is-alarm {
  background: #ef4444;
}
.wb-plan-dot.is-focus {
  width: 18px;
  height: 18px;
  background: #ef4444;
  box-shadow: 0 0 0 8px rgba(239, 68, 68, 0.35);
}
.wb-trend-svg {
  width: 100%;
  height: 96px;
  background: #0f172a;
  border-radius: 6px;
}
.wb-mini-stats {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 8px;
}
.wb-mini-stats > div {
  padding: 8px;
  border-radius: 6px;
  background: #0f172a;
  display: grid;
  gap: 2px;
}
.wb-mini-stats span {
  font-size: 11px;
  color: #94a3b8;
}
.wb-mini-stats strong {
  font-size: 16px;
  color: #f8fafc;
}
.wb-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 6px;
}
.wb-list li {
  display: flex;
  justify-content: space-between;
  font-size: 12px;
  padding: 4px 0;
  border-bottom: 1px dashed #1e293b;
}
.wb-hazard-item {
  padding: 8px 10px;
  border-radius: 6px;
  background: #0f172a;
  border: 1px solid #1e293b;
  display: grid;
  gap: 4px;
}
.wb-hazard-item__head {
  display: flex;
  justify-content: space-between;
  font-size: 12px;
}
.wb-sev {
  color: #fbbf24;
  font-size: 11px;
}
.wb-hazard-item p {
  margin: 0;
  font-size: 12px;
  color: #cbd5e1;
}
.wb-empty {
  margin: 0;
  padding: 16px 8px;
  text-align: center;
  color: #94a3b8;
  font-size: 12px;
}
@media (max-width: 1200px) {
  .wb-grid {
    grid-template-columns: 1fr;
  }
}
</style>
