<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import {
  ArrowLeft,
  ChartNoAxesColumn,
  Cpu,
  Maximize,
  Minimize,
  RefreshCw,
  Settings2,
  TriangleAlert,
  Video,
  Volume2,
  VolumeX
} from '@lucide/vue'
import { api, isAbort, notifyError, session } from '../api'
import { useListLoader } from '../composables/useListLoader'
import { useRealtime } from '../composables/useRealtime'
import { compactCount } from '../dashboard.js'
import { playAlarmTone, unlockAlarmAudio } from '../globalAlert'
import { can, permissionState } from '../permissions'
import { realtimeStatus, retryRealtime } from '../realtime'
import { UiMessage } from '../ui/feedback.js'
import {
  isActiveStatus,
  isHighLevel,
  loadWallboardPrefs,
  reconcileWallboardAlarms,
  saveWallboardPrefs,
  wallboardDeviceRings,
  wallboardOnlineStats,
  wallboardTopAlarmTypes
} from '../wallboard.js'
import WallboardAlarmDetail from '../components/wallboard/WallboardAlarmDetail.vue'
import WallboardAlarmQueue from '../components/wallboard/WallboardAlarmQueue.vue'
import WallboardCenterStage from '../components/wallboard/WallboardCenterStage.vue'
import WallboardTrendChart from '../components/wallboard/WallboardTrendChart.vue'

const emit = defineEmits(['navigate'])
const identity = { tenant: session.tenant, user: session.user }
const prefs = reactive(loadWallboardPrefs(localStorage, identity))
watch(prefs, value => saveWallboardPrefs(localStorage, identity, value))

const now = ref(new Date())
const clock = computed(() => now.value.toLocaleTimeString('zh-CN', { hour12: false }))
const date = computed(() => now.value.toLocaleDateString('zh-CN', { month: 'long', day: 'numeric', weekday: 'short' }).replace('周', ' 周'))
const connection = computed(() => ({ ok: '实时在线', connecting: '连接中', retrying: '重连中' })[realtimeStatus.state] || '连接中断')
const fullscreen = ref(false)
const settings = ref(null)
let clockTimer,
  refreshTimer,
  lastTone = 0

const dashboard = ref(null)
const dashboardError = ref(false)
const dashboardLoader = useListLoader()
const trendDays = ref(7)
const online = computed(() => wallboardOnlineStats(dashboard.value))
const segments = computed(() => wallboardDeviceRings(dashboard.value?.states))
const alarmTypes = computed(() => wallboardTopAlarmTypes(dashboard.value?.alarmTypes, 4))
const alarmTypesEmpty = computed(() => {
  if (dashboard.value) return '时段内暂无告警'
  return dashboardError.value ? '告警类型不可用' : '正在读取告警类型…'
})

const canListSites = computed(() => can(['menu:sites', 'menu:floorplan', 'menu:cameras']))
const camerasEnabled = computed(() => permissionState.menuEnabled('cameras'))
const canListCameras = computed(() => camerasEnabled.value && canListSites.value)
const sites = ref(null)
const cameras = ref(null)
const metaLoader = useListLoader()
const metaError = ref('')
const floors = computed(() => {
  if (!canListSites.value) return []
  const units = new Map(sites.value?.units?.map(u => [u.id, u.name]))
  const buildings = new Map(sites.value?.buildings?.map(b => [b.id, b]))
  return (sites.value?.floors || []).map(f => {
    const b = buildings.get(f.buildingId)
    return { ...f, path: [units.get(b?.unitId), b?.name, f.name].filter(Boolean).join(' / ') }
  })
})
const showVideo = ref(false)
const stage = ref(null)
const monitorRevision = ref(0)

const alarmLoader = useListLoader()
const alarms = ref([])
const counts = reactive({ ACTIVE: null, ACKED: null })
const queueStatus = ref('ACTIVE')
const selectedId = ref('')
const alarmError = ref(false)
const lastSync = ref('')
const ackingId = ref('')
const detail = ref(null)
const queue = computed(() => alarms.value.filter(a => a.status === queueStatus.value))
const focus = computed(() => queue.value.find(a => a.alarmId === selectedId.value) || queue.value[0])
const allowVideo = computed(() => camerasEnabled.value && (canListCameras.value || !!focus.value))
const hasStage = computed(() => floors.value.length > 0 || (showVideo.value && allowVideo.value))
const canAck = computed(() => can('POST /api/v1/alarms/:id/actions'))
const loading = computed(() => alarmLoader.loading.value || dashboardLoader.loading.value || metaLoader.loading.value)
const errors = computed(() => [alarmError.value && '告警', dashboardError.value && '统计', metaError.value].filter(Boolean).join('、'))

function selectAlarm(alarm) {
  selectedId.value = alarm.alarmId
  queueStatus.value = alarm.status
  if (floors.value.some(f => f.id === alarm.location?.floorId)) {
    showVideo.value = false
    stage.value?.locate(alarm)
  }
}

function switchQueue(status) {
  if (queueStatus.value === status) return
  queueStatus.value = status
  selectedId.value = ''
  if (focus.value) selectAlarm(focus.value)
}

function openDetail(alarm, verify = false) {
  detail.value = { alarm, verify }
}

function selectPointAlarm(id) {
  const alarm = alarms.value.find(a => a.alarmId === id)
  if (alarm) selectAlarm(alarm)
}

async function sound() {
  if (!prefs.soundEnabled || Date.now() - lastTone < 3000) return
  lastTone = Date.now()
  if (!(await playAlarmTone())) UiMessage.warning('浏览器已拦截提示音，请检查站点声音权限')
}

function toggleSound() {
  prefs.soundEnabled = !prefs.soundEnabled
  if (prefs.soundEnabled) {
    unlockAlarmAudio()
    lastTone = 0
    void sound()
  }
}

async function loadDashboard(days = trendDays.value) {
  // 实时刷新不要中断正在切换的统计周期。
  if (dashboardLoader.loading.value) return
  try {
    const offset = -new Date().getTimezoneOffset()
    dashboard.value = await dashboardLoader.run(signal => api(`/api/v1/dashboard?days=${days}&offset=${offset}`, { signal }))
    trendDays.value = days
    dashboardError.value = false
  } catch (err) {
    if (!isAbort(err)) dashboardError.value = true
  }
}

// 楼层树和摄像头台账独立刷新，慢请求不阻塞接警。摄像头按 floorId 在本地分组。
async function loadMeta() {
  try {
    const [tree, video] = await metaLoader.run(signal =>
      Promise.allSettled([
        canListSites.value ? api('/api/v1/sites', { signal }) : null,
        canListCameras.value ? api('/api/v1/cameras', { signal }) : null
      ])
    )
    if (tree.status === 'fulfilled') sites.value = tree.value
    if (video.status === 'fulfilled') cameras.value = video.value
    metaError.value = [tree.status === 'rejected' && '楼层', video.status === 'rejected' && '摄像头'].filter(Boolean).join('、')
  } catch (err) {
    if (!isAbort(err)) metaError.value = '现场信息'
  }
}

async function loadAlarms(raised = []) {
  try {
    const [active, acked] = await alarmLoader.run(signal =>
      Promise.allSettled(['ACTIVE', 'ACKED'].map(status => api(`/api/v1/alarms?status=${status}&page=1&pageSize=50`, { signal })))
    )
    const result = reconcileWallboardAlarms(alarms.value, active, acked)
    const firstSync = counts.ACTIVE == null && counts.ACKED == null
    alarms.value = result.alarms
    if (result.activeOk) counts.ACTIVE = result.activeTotal
    if (result.ackedOk) counts.ACKED = result.ackedTotal
    alarmError.value = !result.activeOk || !result.ackedOk
    if (!alarmError.value) lastSync.value = new Date().toLocaleTimeString('zh-CN', { hour12: false })
    if (firstSync && counts.ACTIVE === 0 && counts.ACKED) queueStatus.value = 'ACKED'
    const urgent = result.activeOk && alarms.value.find(a => isActiveStatus(a.status) && raised.includes(a.alarmId))
    if (urgent && prefs.autoPopup) selectAlarm(urgent)
    if (!queue.value.some(a => a.alarmId === selectedId.value)) selectedId.value = queue.value[0]?.alarmId || ''
  } catch (err) {
    if (!isAbort(err)) alarmError.value = true
  }
}

function refresh(full = true, raised = []) {
  void loadAlarms(raised)
  void loadDashboard()
  if (full) void loadMeta()
  monitorRevision.value++
}

async function acknowledge(alarm) {
  if (ackingId.value || !canAck.value || !isActiveStatus(alarm.status)) return
  ackingId.value = alarm.alarmId
  try {
    await api(`/api/v1/alarms/${encodeURIComponent(alarm.alarmId)}/actions`, { method: 'POST', body: JSON.stringify({ action: 'ACKED' }) })
    UiMessage.success(`已接警 · ${alarm.deviceName || alarm.deviceId}`)
    void loadDashboard()
    monitorRevision.value++
    await loadAlarms()
  } catch (err) {
    notifyError(err)
  } finally {
    ackingId.value = ''
  }
}

function onFullscreen() {
  fullscreen.value = Boolean(document.fullscreenElement)
}

async function toggleFullscreen() {
  try {
    if (document.fullscreenElement) await document.exitFullscreen()
    else await document.documentElement.requestFullscreen()
  } catch {
    UiMessage.warning('当前浏览器无法切换全屏')
  }
}

function closeSettings(event) {
  if (settings.value && !settings.value.contains(event.target)) settings.value.open = false
}

watch([canListSites, canListCameras], () => {
  sites.value = null
  cameras.value = null
  void loadMeta()
})
watch(allowVideo, enabled => {
  if (!enabled) showVideo.value = false
})
useRealtime(
  ['alarm', 'state', 'deviceAdded', 'refresh'],
  events => {
    if (alarmLoader.loading.value) return false
    const raised = events.filter(e => e.topic?.includes('/alarm/raised/') && isHighLevel(e.data?.alarmLevel)).map(e => e.data.alarmId)
    if (raised.length) void sound()
    refresh(false, raised)
  },
  { debounce: 450 }
)

onMounted(() => {
  onFullscreen()
  clockTimer = window.setInterval(() => (now.value = new Date()), 1000)
  refreshTimer = window.setInterval(() => {
    if (!alarmLoader.loading.value) refresh()
  }, 60000)
  document.addEventListener('fullscreenchange', onFullscreen)
  document.addEventListener('pointerdown', closeSettings)
  window.addEventListener('pointerdown', unlockAlarmAudio, { once: true, capture: true })
  refresh()
})

onBeforeUnmount(() => {
  window.clearInterval(clockTimer)
  window.clearInterval(refreshTimer)
  document.removeEventListener('fullscreenchange', onFullscreen)
  document.removeEventListener('pointerdown', closeSettings)
  window.removeEventListener('pointerdown', unlockAlarmAudio, true)
})
</script>

<template>
  <div class="wb">
    <header class="wb-head">
      <div class="wb-brand">
        <span aria-hidden="true"><img src="/firepulse-sidebar-dark.svg" alt="" /></span>
        <b>FirePulse</b>
      </div>
      <h1>消控室值守</h1>
      <button
        class="wb-connection"
        :class="{ disconnected: realtimeStatus.state !== 'ok' }"
        :disabled="realtimeStatus.state === 'ok'"
        title="实时通道状态，断线时点击重连"
        @click="retryRealtime"
      >
        <i />{{ connection }}
      </button>
      <div class="wb-time">
        <span>{{ date }}</span
        ><time>{{ clock }}</time>
      </div>
      <nav aria-label="大屏操作">
        <button
          class="wb-icon"
          :title="prefs.soundEnabled ? '关闭告警提示音' : '开启告警提示音'"
          :aria-pressed="prefs.soundEnabled"
          @click="toggleSound"
        >
          <Volume2 v-if="prefs.soundEnabled" /><VolumeX v-else />
        </button>
        <button class="wb-icon" :disabled="loading" title="刷新数据" @click="refresh()"><RefreshCw /></button>
        <details ref="settings" @keydown.esc="settings.open = false">
          <summary class="wb-icon" title="值守设置" aria-label="值守设置"><Settings2 /></summary>
          <div class="wb-options">
            <label>高等级告警自动定位<input v-model="prefs.autoPopup" type="checkbox" /></label>
            <label v-if="floors.length > 1">每 15 秒轮巡楼层<input v-model="prefs.autoCycle" type="checkbox" /></label>
            <small v-if="floors.length > 1 && prefs.autoCycle">有待接警记录时暂停轮巡</small>
          </div>
        </details>
        <button class="wb-icon" :title="fullscreen ? '退出全屏' : '进入全屏'" @click="toggleFullscreen">
          <Minimize v-if="fullscreen" /><Maximize v-else />
        </button>
        <button class="wb-btn" title="返回运行总览" @click="emit('navigate', 'dashboard')"><ArrowLeft /><span>返回平台</span></button>
      </nav>
    </header>

    <div v-if="errors" class="wb-error" role="alert">
      <TriangleAlert />{{ errors }}同步失败，所示数据可能已过期
      <button :disabled="loading" @click="refresh()">重试</button>
    </div>

    <div class="wb-layout">
      <WallboardCenterStage
        v-if="hasStage"
        ref="stage"
        v-model:video="showVideo"
        v-model:blueprint="prefs.blueprintMode"
        :floors="floors"
        :focus="focus"
        :allow-video="allowVideo"
        :can-list-cameras="canListCameras"
        :cameras="canListCameras ? cameras : null"
        :revision="monitorRevision"
        :cycle="prefs.autoCycle && counts.ACTIVE === 0 && !alarmError && !detail && realtimeStatus.state === 'ok'"
        @select="selectPointAlarm"
        @navigate="(...args) => emit('navigate', ...args)"
      />

      <WallboardAlarmQueue
        :alarms="queue"
        :counts="counts"
        :status="queueStatus"
        :focus-id="focus?.alarmId"
        :now-ms="now.getTime()"
        :last-sync="lastSync"
        :failed="alarmError"
        :can-ack="canAck"
        :acking-id="ackingId"
        @switch="switchQueue"
        @select="selectAlarm"
        @ack="acknowledge"
        @detail="openDetail"
        @open-alarms="emit('navigate', 'alarms')"
      />

      <section class="wb-panel wb-health">
        <div class="wb-heading">
          <h2><Cpu />设备状态</h2>
          <span>共 {{ dashboard ? compactCount(online.total) : '—' }} 台</span>
        </div>
        <div v-if="dashboard" class="wb-health-body">
          <div class="wb-ring">
            <svg viewBox="0 0 120 120" aria-hidden="true">
              <circle cx="60" cy="60" r="51" stroke="var(--line)" />
              <template v-for="s in segments" :key="s.key">
                <circle
                  v-if="s.count"
                  cx="60"
                  cy="60"
                  r="51"
                  pathLength="100"
                  :stroke="s.color"
                  :stroke-dasharray="`${s.percent === 100 ? 100 : Math.max(s.percent * 0.75, s.percent - 0.55)} 100`"
                  :stroke-dashoffset="-s.offset"
                />
              </template>
            </svg>
            <strong>{{ online.onlineRateText }}</strong
            ><span>在线率</span>
          </div>
          <div class="wb-state-list">
            <div v-for="s in segments" :key="s.key">
              <i :style="{ background: s.color }" />{{ s.name }}<b :title="String(s.count)">{{ compactCount(s.count) }}</b>
            </div>
          </div>
        </div>
        <div v-else class="wb-empty">{{ dashboardError ? '设备状态不可用' : '正在读取设备状态…' }}</div>
      </section>

      <WallboardTrendChart
        v-if="floors.length || !hasStage"
        :class="floors.length ? 'wb-secondary' : 'wb-main'"
        :items="dashboard?.trend"
        :days="trendDays"
        :loading="dashboardLoader.loading.value"
        :failed="dashboardError"
        @update:days="loadDashboard"
      >
        <button v-if="!floors.length && allowVideo" class="wb-btn" @click="showVideo = true"><Video />视频监控</button>
      </WallboardTrendChart>
      <section v-if="!floors.length" class="wb-panel wb-secondary wb-types">
        <div class="wb-heading">
          <h2><ChartNoAxesColumn />告警类型</h2>
          近 {{ trendDays }} 天
        </div>
        <div v-if="alarmTypes.length" class="wb-bars">
          <div v-for="t in alarmTypes" :key="t.name">
            <span>{{ t.name }}</span>
            <div><i :style="{ width: t.barPercent + '%' }" /></div>
            <b>{{ compactCount(t.count) }}</b>
          </div>
        </div>
        <div v-else class="wb-empty">{{ alarmTypesEmpty }}</div>
      </section>
    </div>
    <WallboardAlarmDetail
      v-if="detail"
      :key="detail.alarm.alarmId"
      v-bind="detail"
      @close="detail = null"
      @updated="refresh(false)"
      @navigate="(...args) => emit('navigate', ...args)"
    />
  </div>
</template>

<style>
.wb {
  --bg: #0a111c;
  --panel: #121e2d;
  --ink: #f0f6ff;
  --muted: #98acc2;
  --line: #29394d;
  --mint: #4ee1bd;
  --red: #ff7878;
  --amber: #ffba6a;
  --blue: #69b9ff;
  --offline: #90a6c1;
  --gap: clamp(12px, 1.1vw, 24px);
  --pad: clamp(16px, 1.5vw, 34px);
  --surface: var(--panel);
  --surface-elevated: #1b2a3c;
  --surface-inset: #0e1926;
  --surface-muted: #162436;
  --surface-sunken: #0b1420;
  --surface-hover: #213247;
  --input-bg: #0e1926;
  --border: var(--line);
  --border-strong: #35465c;
  --border-hover: #4b627e;
  --text: var(--ink);
  --text-strong: var(--ink);
  --text-secondary: #c0cfe0;
  --text-muted: var(--muted);
  --text-disabled: #647b96;
  --text-inverse: #082b29;
  --primary: var(--mint);
  --primary-hover: #7af1d4;
  --primary-pressed: #36c9a5;
  --primary-soft: rgba(78, 225, 189, 0.14);
  --primary-soft-hover: rgba(78, 225, 189, 0.24);
  --primary-border: rgba(78, 225, 189, 0.42);
  --primary-text: var(--mint);
  --info: var(--blue);
  --info-hover: #8ac9ff;
  --info-pressed: #4ea5f5;
  --info-soft: rgba(105, 185, 255, 0.14);
  --info-border: rgba(105, 185, 255, 0.36);
  --info-text: #8cc9ff;
  --success: #34d399;
  --success-hover: #6ee7b7;
  --success-pressed: #10b981;
  --success-soft: rgba(52, 211, 153, 0.14);
  --success-border: rgba(52, 211, 153, 0.38);
  --success-text: #6ee7b7;
  --warning: var(--amber);
  --warning-hover: #ffd094;
  --warning-pressed: #f59e0b;
  --warning-soft: rgba(255, 186, 106, 0.14);
  --warning-border: rgba(255, 186, 106, 0.38);
  --warning-text: #ffd094;
  --danger: var(--red);
  --danger-hover: #ff9898;
  --danger-pressed: #ef4444;
  --danger-soft: rgba(255, 120, 120, 0.15);
  --danger-border: rgba(255, 120, 120, 0.4);
  --danger-text: #ffa6a6;
  color-scheme: dark;
  background: var(--bg);
  color: var(--ink);
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: auto;
  font-size: clamp(14px, 0.94vw, 19px);
  line-height: 1.5;
  scrollbar-color: #364960 transparent;
  scrollbar-width: thin;
}
.wb * {
  scrollbar-width: thin;
  scrollbar-color: #364960 transparent;
}
.wb .lucide {
  width: 1.2em;
  height: 1.2em;
  flex: none;
  stroke-width: 1.9;
}
.wb :where(button:not(.ui-button), summary) {
  color: inherit;
  border: 0;
  padding: 0;
  background: none;
  cursor: pointer;
  font: inherit;
}
.wb .ui-button:not(.ui-button--primary):not(.ui-button--success):not(.ui-button--warning):not(.ui-button--error):not(.ui-button--info):not(.ui-button--text) {
  background: #1b2a3c;
  border-color: #35465c;
  color: #d2dfed;
}
.wb .ui-button:not(.ui-button--primary):not(.ui-button--success):not(.ui-button--warning):not(.ui-button--error):not(.ui-button--info):not(.ui-button--text):hover:not(:disabled) {
  background: #283a4f;
  border-color: #4b627e;
  color: #ffffff;
}
.wb .ui-button svg {
  width: 14px;
  height: 14px;
}
.wb button:disabled {
  cursor: default;
  opacity: 0.5;
}
.wb :focus-visible {
  outline: 2px solid var(--blue);
  outline-offset: -2px;
}
.wb .wb-btn,
.wb .wb-icon,
.wb-switch button {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  gap: 0.48em;
  height: 2.45em;
  padding: 0 0.88em;
  font-size: 0.94em;
  font-weight: 500;
  white-space: nowrap;
  color: #d2dfed;
  border: 1px solid #35465c;
  border-radius: 8px;
  background: #1b2a3c;
  transition:
    background 0.15s,
    color 0.15s;
}
.wb .wb-icon {
  width: 2.45em;
  padding: 0;
  color: #b3c3d6;
  border-color: transparent;
  background: transparent;
  font-size: 1em;
}
.wb .wb-btn:hover:not(:disabled),
.wb .wb-icon:hover:not(:disabled),
.wb details[open] summary {
  background: #283a4f;
  color: white;
}
.wb .wb-btn.primary {
  background: var(--mint);
  color: #082b29;
  border-color: transparent;
  font-weight: 650;
}
.wb .wb-btn.primary:hover:not(:disabled) {
  background: #7af1d4;
  color: #042720;
}
.wb-switch {
  display: flex;
  align-items: center;
  padding: 3px;
  background: #0a1523;
  border-radius: 9px;
  gap: 2px;
}
.wb-switch button {
  border: 0;
  background: none;
  height: 2.16em;
  font-size: 0.9em;
  color: var(--muted);
  border-radius: 6px;
}
.wb-switch button:hover {
  color: white;
}
.wb-switch button.active {
  background: #25374a;
  color: var(--ink);
  box-shadow: 0 1px 3px #0003;
}
.wb-head,
.wb-brand,
.wb-time,
.wb-head nav,
.wb-connection,
.wb-options label,
.wb-error,
.wb-heading,
.wb-heading h2 {
  display: flex;
  align-items: center;
}
.wb-head {
  flex: none;
  min-height: clamp(64px, 8vh, 100px);
  padding: 0 var(--pad);
  border-bottom: 1px solid var(--line);
  background: #101a28;
  gap: 1.35em;
}
.wb-brand {
  gap: 9px;
  font:
    650 1.55em/1 'Segoe UI',
    sans-serif;
  letter-spacing: -0.03em;
}
.wb-brand b {
  font-weight: inherit;
}
.wb-brand span {
  width: 1.38em;
  overflow: hidden;
  display: flex;
}
.wb-brand img {
  max-width: none;
  height: 1.6em;
}
.wb-head h1 {
  font-size: 1.3em;
  font-weight: 600;
  margin: 0;
  letter-spacing: 0.05em;
  border-left: 1px solid #394759;
  padding-left: 1em;
  line-height: 1.2;
}
.wb button.wb-connection {
  gap: 0.6em;
  opacity: 1;
  font-size: 0.9em;
}
.wb-connection {
  color: var(--mint);
}
.wb-connection.disconnected {
  color: var(--amber);
}
.wb-connection i {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: currentColor;
  box-shadow: 0 0 0 4px color-mix(in srgb, currentColor 11%, transparent);
}
.wb-time {
  margin-left: auto;
  gap: 1em;
  color: var(--muted);
}
.wb-time time {
  color: var(--ink);
  font:
    600 1.55em/1.2 'Segoe UI',
    sans-serif;
  font-variant-numeric: tabular-nums;
  letter-spacing: 0.025em;
}
.wb-head nav {
  gap: 0.32em;
  padding-left: 1.15em;
  border-left: 1px solid var(--line);
}
.wb-head nav .wb-btn {
  margin-left: 0.55em;
}
.wb-head details {
  position: relative;
}
.wb-head summary::-webkit-details-marker {
  display: none;
}
.wb-options {
  position: absolute;
  right: 0;
  top: calc(100% + 8px);
  width: 17em;
  border: 1px solid #354861;
  background: #19293b;
  padding: 0.6em 1.15em;
  border-radius: 12px;
  box-shadow: 0 12px 40px #02081180;
  z-index: 20;
}
.wb-options label {
  padding: 0.68em 0;
  justify-content: space-between;
  cursor: pointer;
}
.wb-options input {
  accent-color: var(--mint);
  width: 18px;
  height: 18px;
}
.wb-options small {
  display: block;
  color: var(--muted);
  padding-bottom: 0.6em;
}
.wb-error {
  color: #ffcc8c;
  padding: 0.55em var(--pad);
  background: #3b2b21;
  gap: 0.6em;
}
.wb-error button {
  color: white;
  margin-left: auto;
  flex: none;
}
.wb-layout {
  display: grid;
  flex: 1;
  grid-template-columns: minmax(0, 4fr) minmax(0, 6fr) clamp(360px, 30vw, 720px);
  grid-template-rows: minmax(0, 1fr) clamp(190px, 26.5vh, 360px);
  grid-template-areas: 'main main queue' 'health secondary queue';
  gap: var(--gap);
  min-height: 580px;
  padding: var(--gap) var(--pad) var(--pad);
}
.wb-panel {
  display: flex;
  flex-direction: column;
  min-height: 0;
  min-width: 0;
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: 15px;
  overflow: hidden;
}
.wb-main {
  grid-area: main;
}
.wb-secondary {
  grid-area: secondary;
}
.wb-health {
  grid-area: health;
}
.wb-heading {
  flex: none;
  padding: 1.15em 1.35em 0;
  gap: 0.8em;
  justify-content: space-between;
  color: var(--muted);
}
.wb-heading h2 {
  margin: 0;
  color: var(--ink);
  gap: 0.56em;
  font-weight: 600;
  font-size: 1.15em;
  line-height: 1.5;
}
.wb-heading h2 .lucide {
  color: var(--mint);
  width: 1.15em;
  height: 1.15em;
}
.wb-health-body {
  flex: 1;
  min-height: 0;
  display: flex;
  align-items: center;
  justify-content: space-evenly;
  padding: 0.75em 1.35em 1.2em;
  gap: 8%;
}
.wb-ring {
  flex: 0 1 46%;
  height: 100%;
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  font-size: 0.9em;
  color: var(--muted);
  container-type: size;
}
.wb-ring svg {
  position: absolute;
  width: 100%;
  height: 100%;
  transform: rotate(-90deg);
  fill: none;
  stroke-width: 9;
}
.wb-ring strong {
  font:
    600 min(18cqh, 18cqw)/1.35 'Segoe UI',
    sans-serif;
  color: var(--ink);
  letter-spacing: -0.035em;
}
.wb-ring span {
  font-size: min(11cqh, 11cqw, 1.1em);
}
.wb-state-list,
.wb-bars {
  display: grid;
  align-content: space-evenly;
  flex: 1;
  min-height: 0;
  height: 100%;
  overflow: auto;
  gap: 0.25em;
}
.wb-state-list div,
.wb-bars > div {
  display: flex;
  align-items: center;
  gap: 0.7em;
  color: #b6c7da;
  font-size: 0.94em;
}
.wb-state-list i {
  width: 0.62em;
  height: 0.62em;
  border-radius: 50%;
}
.wb-state-list b,
.wb-bars b {
  margin-left: auto;
  color: var(--ink);
  font:
    600 1.18em/1.3 'Segoe UI',
    sans-serif;
}
.wb-bars {
  padding: 0.65em 1.4em 1.1em;
}
.wb-bars > div > div {
  flex: 1;
  height: 0.45em;
  background: #253448;
  border-radius: 9px;
}
.wb-bars i {
  height: 100%;
  background: var(--blue);
  border-radius: inherit;
  display: block;
}
.wb-bars span {
  width: 6.5em;
}
.wb-bars b {
  min-width: 3em;
  text-align: right;
}
.wb-empty {
  display: flex;
  flex: 1;
  align-items: center;
  justify-content: center;
  flex-direction: column;
  gap: 0.75em;
  color: var(--muted);
  text-align: center;
  padding: 1.25em;
}
@media (max-width: 1150px) {
  .wb-layout {
    grid-template-columns: minmax(0, 47fr) minmax(0, 53fr) 340px;
  }
  .wb-head {
    gap: 1em;
  }
  .wb-time span {
    display: none;
  }
  .wb-health-body {
    gap: 5%;
    padding-inline: 1em;
  }
}
@media (max-width: 950px) {
  .wb-layout {
    flex: none;
    grid-template-areas: 'main main' 'queue queue' 'health secondary';
    grid-template-columns: minmax(0, 44fr) minmax(0, 56fr);
    grid-template-rows: clamp(365px, 49vh, 600px) clamp(400px, 54vh, 650px) 230px;
  }
  .wb-head {
    position: sticky;
    top: 0;
    z-index: 25;
  }
  .wb-brand b,
  .wb-head nav .wb-btn span {
    display: none;
  }
  .wb-head nav .wb-btn {
    margin-left: 0;
    padding-inline: 0.55em;
  }
}
@media (max-width: 670px) {
  .wb-head {
    min-height: 0;
    padding-block: 0.75em;
    gap: 0.55em;
    flex-wrap: wrap;
  }
  .wb-brand {
    font-size: 1.2em;
  }
  .wb-head h1 {
    font-size: 1.16em;
    border: 0;
    padding: 0;
  }
  .wb-time time {
    font-size: 1.3em;
  }
  .wb-head nav {
    width: 100%;
    justify-content: space-between;
    padding: 0;
    border: 0;
  }
  .wb-head details .wb-options {
    right: 50%;
    transform: translateX(50%);
  }
  .wb-layout {
    grid-template-areas: 'main' 'queue' 'health' 'secondary';
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: 370px 510px 212px 225px;
  }
}
</style>
