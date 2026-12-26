<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  Activity,
  AlertTriangle,
  Bot,
  Check,
  ClipboardCheck,
  Clock3,
  Cpu,
  Eye,
  ExternalLink,
  Grid2x2,
  Layers,
  MapPin,
  Radio,
  ShieldCheck,
  Sparkles,
  Square,
  Video,
  X,
  ZoomIn,
  ZoomOut
} from '@lucide/vue'
import { formatTime } from '../../api'
import { alarmLevel, alarmStatuses, alarmType, label } from '../../labels'
import { can } from '../../permissions'
import { compactCount } from '../../dashboard.js'
import {
  alarmElapsedMs,
  alarmHeadline,
  alarmLocationText,
  formatElapsedMs,
  isActiveStatus,
  isSlaBreached,
  normalizeRiskBadge,
  wallboardLevelBreakdown,
  wallboardTopAlarmTypes
} from '../../wallboard.js'
import AlarmLinkedCameras from '../AlarmLinkedCameras.vue'
import CameraPlayer from '../CameraPlayer.vue'

const props = defineProps({
  mode: { type: String, default: 'floorplan' }, // 'floorplan' | 'video' | 'overview'
  focusAlarm: { type: Object, default: null },
  sites: { type: Object, default: () => ({ units: [], buildings: [], floors: [] }) },
  selectedUnitId: { type: String, default: '' },
  selectedFloorId: { type: String, default: '' },
  floorMonitor: { type: Object, default: null },
  floorPlanUrl: { type: String, default: '' },
  floorLoading: { type: Boolean, default: false },
  floorCameras: { type: Array, default: () => [] },
  allCameras: { type: Array, default: () => [] },
  mediaConfigured: { type: Boolean, default: true },
  camerasEnabled: { type: Boolean, default: false },
  canListCameras: { type: Boolean, default: false },
  sitesEnabled: { type: Boolean, default: true },
  aiEnabled: { type: Boolean, default: false },
  canAck: { type: Boolean, default: false },
  canDispose: { type: Boolean, default: false },
  canRunAi: { type: Boolean, default: false },
  blueprintMode: { type: Boolean, default: true },
  nowMs: { type: Number, default: () => Date.now() },
  ackingId: { type: String, default: '' },
  focusTelemetry: { type: Object, default: null },
  focusTelemetryLoading: { type: Boolean, default: false },
  focusAnalysis: { type: Object, default: null },
  focusAnalysisLoading: { type: Boolean, default: false },
  focusAnalysisProgress: { type: Object, default: null },
  dashboard: { type: Object, default: null },
  realtimeLog: { type: Array, default: () => [] }
})

const emit = defineEmits([
  'update:mode',
  'update:selectedFloorId',
  'update:blueprintMode',
  'ack',
  'open-disposition',
  'run-ai',
  'navigate',
  'select-alarm'
])

const zoom = ref(1)
const statusFilter = ref('ALL')
const showCamerasOnMap = ref(true)
const selectedPoint = ref(null)
const popupCamera = ref(null)
const videoSubMode = ref('linked')
const wallLayout = ref(4)
const wallCameraIds = ref([])
let wallInitialized = false

const POINT_STATUS_LABELS = { ALARM: '告警中', ONLINE: '在线', OFFLINE: '离线', UNKNOWN: '未知' }
const POINT_STATUS_RANK = { ALARM: 0, OFFLINE: 1, ONLINE: 2 }

let dragState = null
function adjustZoom(delta) {
  zoom.value = Math.min(3.5, Math.max(1, Math.round((zoom.value + delta) * 100) / 100))
}
function onPlanWheel(e) {
  if (!e.ctrlKey && !e.metaKey) return
  e.preventDefault()
  adjustZoom(e.deltaY < 0 ? 0.25 : -0.25)
}
function startDrag(e) {
  if (e.button !== 0 || e.target.closest('button') || e.pointerType === 'touch') return
  const box = e.currentTarget
  box.setPointerCapture(e.pointerId)
  dragState = { x: e.clientX + box.scrollLeft, y: e.clientY + box.scrollTop }
}
function moveDrag(e) {
  if (dragState && e.currentTarget.hasPointerCapture(e.pointerId)) {
    e.currentTarget.scrollTo(dragState.x - e.clientX, dragState.y - e.clientY)
  }
}

watch(
  () => props.selectedFloorId,
  () => {
    zoom.value = 1
    selectedPoint.value = null
  }
)

watch(
  () => props.focusAlarm?.alarmId,
  id => {
    if (id) videoSubMode.value = 'linked'
    else if (props.canListCameras && props.allCameras.length) videoSubMode.value = 'wall'
  },
  { immediate: true }
)

watch(
  () => props.allCameras,
  list => {
    const validIds = new Set(list.map(c => c.id))
    if (!wallInitialized) {
      if (!list.length) return
      wallCameraIds.value = list
        .filter(c => c.enabled !== false)
        .slice(0, 4)
        .map(c => c.id)
      wallInitialized = true
      return
    }
    const next = wallCameraIds.value.filter(id => validIds.has(id))
    if (next.length !== wallCameraIds.value.length) wallCameraIds.value = next
  },
  { immediate: true }
)

const floorOptions = computed(() => {
  const unitMap = new Map((props.sites?.units || []).map(u => [u.id, u]))
  const bldMap = new Map((props.sites?.buildings || []).map(b => [b.id, b]))
  const counts = props.floorMonitor?.floorCounts || {}
  return (props.sites?.floors || [])
    .map(f => {
      const b = bldMap.get(f.buildingId)
      const u = b ? unitMap.get(b.unitId) : null
      return {
        id: f.id,
        name: f.name,
        buildingId: f.buildingId,
        buildingName: b?.name || '',
        unitId: u?.id || '',
        unitName: u?.name || '',
        hasPlan: Boolean(f.plan),
        alarmCount: Number(counts[f.id] || 0),
        fullLabel: [u?.name, b?.name, f.name].filter(Boolean).join(' / ')
      }
    })
    .filter(f => !props.selectedUnitId || f.unitId === props.selectedUnitId)
    .sort((a, b) => b.alarmCount - a.alarmCount || Number(b.hasPlan) - Number(a.hasPlan) || a.fullLabel.localeCompare(b.fullLabel))
})

const alarmFloors = computed(() => floorOptions.value.filter(f => f.alarmCount > 0).slice(0, 6))

const currentFloorMeta = computed(() => {
  const fl = props.floorMonitor?.floor
  if (fl) return [fl.unitName, fl.buildingName, fl.name].filter(Boolean).join(' · ')
  return floorOptions.value.find(f => f.id === props.selectedFloorId)?.fullLabel || ''
})

const filteredPoints = computed(() => {
  const list = props.floorMonitor?.points || []
  const filtered = statusFilter.value === 'ALL' ? list : list.filter(p => p.businessStatus === statusFilter.value)
  return [...filtered].sort((a, b) => (POINT_STATUS_RANK[a.businessStatus] ?? 3) - (POINT_STATUS_RANK[b.businessStatus] ?? 3))
})

const mappedPoints = computed(() => filteredPoints.value.filter(p => p.x != null && p.y != null))
const mappedCameras = computed(() => props.floorCameras.filter(c => c.enabled !== false && c.x != null && c.y != null))

const wallCameras = computed(() => {
  const byId = new Map(props.allCameras.map(c => [c.id, c]))
  return wallCameraIds.value
    .map(id => byId.get(id))
    .filter(Boolean)
    .slice(0, wallLayout.value)
})

function toggleWallCam(id) {
  const idx = wallCameraIds.value.indexOf(id)
  if (idx >= 0) {
    wallCameraIds.value = wallCameraIds.value.filter(v => v !== id)
    return
  }
  const next = [...wallCameraIds.value, id]
  while (next.length > wallLayout.value) next.shift()
  wallCameraIds.value = next
}

const focusLocation = computed(() => alarmLocationText(props.focusAlarm))
const focusHeadline = computed(() => alarmHeadline(props.focusAlarm))
const focusTiming = computed(() => ({
  breached: isSlaBreached(props.focusAlarm, props.nowMs),
  elapsed: formatElapsedMs(alarmElapsedMs(props.focusAlarm, props.nowMs))
}))

const telemetryEntries = computed(() => {
  const raw = props.focusTelemetry?.properties
  if (!raw || typeof raw !== 'object') return []
  return Object.entries(raw)
    .filter(([, v]) => v !== null && v !== undefined && typeof v !== 'object')
    .slice(0, 8)
    .map(([k, v]) => ({ key: k, value: typeof v === 'boolean' ? (v ? '是' : '否') : String(v) }))
})

const aiRisk = computed(() => (props.focusAnalysis?.riskLevel ? normalizeRiskBadge(props.focusAnalysis.riskLevel, 'alarm') : null))
const aiTopCauses = computed(() => {
  const structured = props.focusAnalysis?.causes
  if (Array.isArray(structured) && structured.length) {
    return structured.slice(0, 2).map(c => ({
      text: c.reason,
      confidence: Number.isFinite(Number(c.confidence)) && c.confidence > 0 ? `${Math.round(c.confidence * 100)}%` : ''
    }))
  }
  return (props.focusAnalysis?.possibleReasons || []).slice(0, 2).map(r => ({ text: r, confidence: '' }))
})

const levelRows = computed(() => wallboardLevelBreakdown(props.dashboard?.levels))
const alarmTypeRows = computed(() => wallboardTopAlarmTypes(props.dashboard?.alarmTypes, 6))
const statusCounts = computed(() => {
  const st = props.dashboard?.alarmStatuses || {}
  return [
    { key: 'ACTIVE', label: '活动中', count: Number(st.ACTIVE || 0), color: '#ff4d5a' },
    { key: 'ACKED', label: '已确认', count: Number(st.ACKED || 0), color: '#fbbf24' },
    { key: 'RECOVERED', label: '已恢复', count: Number(st.RECOVERED || 0), color: '#10b981' },
    { key: 'CLOSED', label: '已关闭', count: Number(st.CLOSED || 0), color: '#38bdf8' }
  ]
})

const statusLabel = status => POINT_STATUS_LABELS[status] || status

function handlePointClick(pt) {
  selectedPoint.value = pt
  if (pt.topAlarm?.alarmId) {
    emit('select-alarm', pt.topAlarm.alarmId)
  }
}

function onModalKeyDown(e) {
  if (e.key === 'Escape' && popupCamera.value) {
    popupCamera.value = null
  }
}

onMounted(() => {
  window.addEventListener('keydown', onModalKeyDown)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onModalKeyDown)
})
</script>

<template>
  <div class="wb-stage">
    <!-- 顶部主视口模式切换栏 -->
    <div class="wb-stage__head">
      <div class="wb-stage__title">
        <span class="wb-stage__dot" :class="{ 'is-alarm': Boolean(focusAlarm) }" />
        <div class="wb-stage__title-copy">
          <strong>
            {{ focusAlarm ? `焦点警情 · ${focusAlarm.deviceName || focusAlarm.deviceId}` : '消控全域态势主视口' }}
          </strong>
          <small v-if="focusAlarm">
            {{ alarmType(focusAlarm.alarmType) }} · {{ label(alarmStatuses, focusAlarm.status) }}
            <template v-if="focusLocation"> · {{ focusLocation }}</template>
          </small>
          <small v-else>{{ currentFloorMeta || '实时监测各楼层点位、设备状态与联动视频' }}</small>
        </div>
      </div>

      <div class="wb-stage__modes" role="tablist" aria-label="主视口切换">
        <button
          v-if="sitesEnabled"
          type="button"
          :class="{ active: mode === 'floorplan' }"
          @click="emit('update:mode', 'floorplan')"
        >
          <MapPin />平面态势
        </button>
        <button
          v-if="canListCameras || (camerasEnabled && focusAlarm)"
          type="button"
          :class="{ active: mode === 'video' }"
          @click="emit('update:mode', 'video')"
        >
          <Video />{{ focusAlarm ? '联动视频' : '视频监控' }}
        </button>
        <button type="button" :class="{ active: mode === 'overview' }" @click="emit('update:mode', 'overview')">
          <Activity />态势总览
        </button>
      </div>
    </div>

    <!-- Primary interactive viewport -->
    <div class="wb-stage__viewport">
      <!-- MODE 1: FLOOR PLAN / TACTICAL POINT MATRIX -->
      <template v-if="mode === 'floorplan' && sitesEnabled">
        <div class="wb-mapbar">
          <div class="wb-mapbar__left">
            <select
              v-if="floorOptions.length"
              class="wb-hud-select"
              :value="selectedFloorId"
              aria-label="切换监测楼层"
              @change="emit('update:selectedFloorId', $event.target.value)"
            >
              <option v-for="fl in floorOptions" :key="fl.id" :value="fl.id">
                {{ fl.fullLabel }}{{ fl.alarmCount ? ` [告警 ${fl.alarmCount}]` : fl.hasPlan ? ' [平面图]' : '' }}
              </option>
            </select>
            <div v-if="floorMonitor?.summary" class="wb-chip-group">
              <button type="button" :class="{ active: statusFilter === 'ALL' }" @click="statusFilter = 'ALL'">
                全 {{ floorMonitor.summary.total }}
              </button>
              <button
                type="button"
                class="is-alarm"
                :class="{ active: statusFilter === 'ALARM' }"
                @click="statusFilter = 'ALARM'"
              >
                警 {{ floorMonitor.summary.alarm }}
              </button>
              <button
                type="button"
                class="is-online"
                :class="{ active: statusFilter === 'ONLINE' }"
                @click="statusFilter = 'ONLINE'"
              >
                线 {{ floorMonitor.summary.online }}
              </button>
              <button
                type="button"
                class="is-offline"
                :class="{ active: statusFilter === 'OFFLINE' }"
                @click="statusFilter = 'OFFLINE'"
              >
                离 {{ floorMonitor.summary.offline }}
              </button>
            </div>
          </div>

          <div class="wb-mapbar__right">
            <button
              v-if="canListCameras && floorCameras.length"
              type="button"
              class="wb-mini-btn"
              :class="{ active: showCamerasOnMap }"
              title="显示或隐藏楼层摄像头"
              @click="showCamerasOnMap = !showCamerasOnMap"
            >
              <Video />{{ floorCameras.length }}
            </button>
            <template v-if="floorPlanUrl">
              <button
                type="button"
                class="wb-mini-btn"
                :class="{ active: blueprintMode }"
                title="切换暗夜蓝图滤镜，让浅色 CAD 平面图融入深色大屏"
                @click="emit('update:blueprintMode', !blueprintMode)"
              >
                <Eye />{{ blueprintMode ? '蓝图' : '原图' }}
              </button>
              <button type="button" class="wb-mini-btn" :disabled="zoom <= 1" title="缩小" @click="adjustZoom(-0.5)">
                <ZoomOut />
              </button>
              <button type="button" class="wb-mini-btn" :disabled="zoom === 1" title="重置缩放" @click="zoom = 1">
                {{ Math.round(zoom * 100) }}%
              </button>
              <button type="button" class="wb-mini-btn" :disabled="zoom >= 3.5" title="放大" @click="adjustZoom(0.5)">
                <ZoomIn />
              </button>
            </template>
            <button
              v-if="can('menu:floorplan')"
              type="button"
              class="wb-mini-btn"
              title="打开完整平面监控页"
              @click="emit('navigate', 'floorplan', selectedFloorId ? { floorId: selectedFloorId } : null)"
            >
              <ExternalLink />
            </button>
          </div>
        </div>

        <div v-if="alarmFloors.length" class="wb-alarm-floors">
          <span class="wb-alarm-floors__label">告警楼层快切</span>
          <button
            v-for="fl in alarmFloors"
            :key="fl.id"
            type="button"
            class="wb-alarm-floors__pill"
            :class="{ active: fl.id === selectedFloorId }"
            @click="emit('update:selectedFloorId', fl.id)"
          >
            {{ fl.buildingName ? `${fl.buildingName} · ${fl.name}` : fl.name }}
            <b>{{ fl.alarmCount }}</b>
          </button>
        </div>

        <div class="wb-plan-container" :class="{ 'is-loading': floorLoading }">
          <div v-if="!floorOptions.length" class="wb-stage-empty">
            <Layers class="wb-stage-empty__icon" />
            <strong>尚未配置联网单位与楼层</strong>
            <p>在「单位建筑」维护建筑楼层并上传平面图后，大屏将自动呈现实时点位态势与告警定位。</p>
            <div class="wb-stage-empty__acts">
              <button v-if="can('menu:sites')" type="button" class="wb-cta-btn" @click="emit('navigate', 'sites')">
                配置单位与楼层
              </button>
              <button type="button" class="wb-cta-btn is-ghost" @click="emit('update:mode', 'overview')">切换态势总览</button>
            </div>
          </div>

          <!-- Interactive floor plan canvas -->
          <div
            v-else-if="floorPlanUrl"
            class="wb-plan-scroll"
            @pointerdown="startDrag"
            @pointermove="moveDrag"
            @lostpointercapture="dragState = null"
            @wheel="onPlanWheel"
          >
            <div
              class="wb-plan-canvas"
              :class="{ 'is-fit': zoom === 1 }"
              :style="zoom > 1 ? { width: `${zoom * 100}%` } : undefined"
            >
              <img
                :src="floorPlanUrl"
                draggable="false"
                alt="消控楼层平面图"
                class="wb-plan-img"
                :class="{ 'is-blueprint': blueprintMode }"
              />

              <!-- Mapped device points -->
              <button
                v-for="pt in mappedPoints"
                :key="pt.id"
                type="button"
                class="wb-marker"
                :class="[
                  `is-${String(pt.businessStatus || 'UNKNOWN').toLowerCase()}`,
                  {
                    'is-focus': focusAlarm && pt.deviceId === focusAlarm.deviceId,
                    'is-selected': selectedPoint?.id === pt.id
                  }
                ]"
                :style="{ left: `${pt.x * 100}%`, top: `${pt.y * 100}%` }"
                :title="`${pt.name || pt.deviceName || pt.deviceId} · ${statusLabel(pt.businessStatus)}`"
                @click.stop="handlePointClick(pt)"
              >
                <span v-if="pt.businessStatus === 'ALARM' || (focusAlarm && pt.deviceId === focusAlarm.deviceId)" class="wb-marker__wave" />
                <span class="wb-marker__core">
                  <AlertTriangle v-if="pt.businessStatus === 'ALARM'" />
                </span>
                <span class="wb-marker__tag">{{ pt.name || pt.deviceName || pt.deviceId }}</span>
              </button>

              <!-- 平面图摄像头点位 -->
              <template v-if="canListCameras && showCamerasOnMap">
                <button
                  v-for="cam in mappedCameras"
                  :key="`cam-${cam.id}`"
                  type="button"
                  class="wb-marker is-camera"
                  :class="{ 'is-offline': cam.status === 'offline' }"
                  :style="{ left: `${cam.x * 100}%`, top: `${cam.y * 100}%` }"
                  :title="`实时监看：${cam.name}`"
                  @click.stop="popupCamera = cam"
                >
                  <span class="wb-marker__core"><Video /></span>
                  <span class="wb-marker__tag">{{ cam.name }}</span>
                </button>
              </template>
            </div>
          </div>

          <!-- Graceful Point Tactical Matrix when floor has no uploaded plan image -->
          <div v-else class="wb-matrix-wrap">
            <div class="wb-matrix-banner">
              <span>当前楼层暂未上传平面图，已切换为实时点位态势矩阵</span>
              <button v-if="can('menu:sites')" type="button" @click="emit('navigate', 'sites')">去上传平面图</button>
            </div>
            <div v-if="!filteredPoints.length && !(canListCameras && floorCameras.length)" class="wb-stage-empty is-compact">
              <p>该楼层当前筛选条件下暂无布点设备</p>
            </div>
            <div v-else class="wb-point-matrix">
              <button
                v-for="pt in filteredPoints"
                :key="pt.id"
                type="button"
                class="wb-pt-tile"
                :class="[
                  `is-${String(pt.businessStatus || 'UNKNOWN').toLowerCase()}`,
                  { 'is-focus': focusAlarm && pt.deviceId === focusAlarm.deviceId }
                ]"
                @click="handlePointClick(pt)"
              >
                <div class="wb-pt-tile__top">
                  <i class="wb-pt-tile__dot" />
                  <strong :title="pt.name || pt.deviceName || pt.deviceId">{{ pt.name || pt.deviceName || pt.deviceId }}</strong>
                  <span>{{ statusLabel(pt.businessStatus) }}</span>
                </div>
                <small>{{ pt.deviceId }}</small>
                <p v-if="pt.topAlarm">{{ alarmType(pt.topAlarm.alarmType) }} · {{ alarmLevel(pt.topAlarm.alarmLevel) }}</p>
              </button>
              <button
                v-for="cam in canListCameras && showCamerasOnMap ? floorCameras : []"
                :key="`mcam-${cam.id}`"
                type="button"
                class="wb-pt-tile is-camera"
                @click="popupCamera = cam"
              >
                <div class="wb-pt-tile__top">
                  <Video class="wb-pt-tile__cam-icon" />
                  <strong :title="cam.name">{{ cam.name }}</strong>
                  <span>视频</span>
                </div>
                <small>{{ cam.accessType === 'gb28181' ? 'GB/T 28181' : String(cam.accessType || '').toUpperCase() }}</small>
              </button>
            </div>
          </div>

          <!-- Floating selected point HUD card -->
          <div v-if="selectedPoint" class="wb-point-hud">
            <div class="wb-point-hud__head">
              <strong>{{ selectedPoint.name || selectedPoint.deviceName || selectedPoint.deviceId }}</strong>
              <span class="wb-point-hud__badge" :class="`is-${String(selectedPoint.businessStatus || '').toLowerCase()}`">
                {{ statusLabel(selectedPoint.businessStatus) }}
              </span>
              <button type="button" class="wb-point-hud__close" aria-label="关闭" @click="selectedPoint = null"><X /></button>
            </div>
            <div class="wb-point-hud__meta">
              <span>设备：{{ selectedPoint.deviceId }}</span>
              <span>最近上报：{{ selectedPoint.lastSeenAt ? formatTime(selectedPoint.lastSeenAt) : '—' }}</span>
            </div>
            <p v-if="selectedPoint.topAlarm" class="wb-point-hud__alarm">
              {{ alarmType(selectedPoint.topAlarm.alarmType) }}：{{ selectedPoint.topAlarm.content || '活动告警中' }}
            </p>
            <div class="wb-point-hud__acts">
              <button
                v-if="can('menu:devices')"
                type="button"
                class="wb-mini-btn"
                @click="emit('navigate', 'devices', { deviceId: selectedPoint.deviceId })"
              >
                设备详情
              </button>
              <button
                v-if="selectedPoint.topAlarm?.alarmId && can('menu:alarms')"
                type="button"
                class="wb-mini-btn active"
                @click="emit('navigate', 'alarms', { alarmId: selectedPoint.topAlarm.alarmId })"
              >
                处置告警
              </button>
            </div>
          </div>
        </div>
      </template>

      <!-- 模式二：告警联动视频与值守视频墙 -->
      <template v-else-if="mode === 'video' && (canListCameras || (camerasEnabled && focusAlarm))">
        <div class="wb-videobar">
          <div class="wb-videobar__left">
            <button
              v-if="focusAlarm"
              type="button"
              class="wb-mini-btn"
              :class="{ active: videoSubMode === 'linked' || !canListCameras }"
              @click="videoSubMode = 'linked'"
            >
              <Radio />告警联动视频
            </button>
            <button
              v-if="canListCameras"
              type="button"
              class="wb-mini-btn"
              :class="{ active: videoSubMode === 'wall' || !focusAlarm }"
              @click="videoSubMode = 'wall'"
            >
              <Grid2x2 />值守视频墙
            </button>
          </div>
          <div v-if="canListCameras && (videoSubMode === 'wall' || !focusAlarm)" class="wb-videobar__right">
            <button type="button" class="wb-mini-btn" :class="{ active: wallLayout === 1 }" @click="wallLayout = 1">
              <Square />单画
            </button>
            <button type="button" class="wb-mini-btn" :class="{ active: wallLayout === 4 }" @click="wallLayout = 4">
              <Grid2x2 />四宫格
            </button>
            <button v-if="can('menu:cameras')" type="button" class="wb-mini-btn" @click="emit('navigate', 'cameras')">
              视频中心
            </button>
          </div>
        </div>

        <div class="wb-video-body">
          <template v-if="focusAlarm && (videoSubMode === 'linked' || !canListCameras)">
            <AlarmLinkedCameras :alarm="focusAlarm" :auto-play="true" />
          </template>
          <template v-else-if="!canListCameras">
            <div class="wb-stage-empty">
              <Video class="wb-stage-empty__icon" />
              <strong>当前账号仅支持告警联动视频</strong>
              <p>新告警到达时将自动匹配关联摄像头进行实时监看。</p>
            </div>
          </template>
          <template v-else>
            <div v-if="!allCameras.length" class="wb-stage-empty">
              <Video class="wb-stage-empty__icon" />
              <strong>尚未接入监控摄像头</strong>
              <p>支持 GB/T 28181 国标与 RTSP/RTMP 摄像头接入，配置后可在此多画面实时值守。</p>
              <button v-if="can('menu:cameras')" type="button" class="wb-cta-btn" @click="emit('navigate', 'cameras')">
                配置视频监控
              </button>
            </div>
            <div v-else-if="!mediaConfigured" class="wb-stage-empty">
              <Video class="wb-stage-empty__icon" />
              <strong>流媒体服务未配置（共登记 {{ allCameras.length }} 路摄像头）</strong>
              <p>启动视频流媒体服务并配置 IOT_ZLM_URL 后即可在大屏实时播放与抓拍。</p>
            </div>
            <div v-else class="wb-wall-layout">
              <div class="wb-cam-strip">
                <button
                  v-for="cam in allCameras.slice(0, 12)"
                  :key="cam.id"
                  type="button"
                  class="wb-cam-pill"
                  :class="{ active: wallCameraIds.includes(cam.id), offline: cam.status === 'offline' }"
                  @click="toggleWallCam(cam.id)"
                >
                  <i />
                  <span>{{ cam.name }}</span>
                </button>
              </div>
              <div class="wb-cam-grid" :class="`cols-${wallLayout}`">
                <CameraPlayer
                  v-for="cam in wallCameras"
                  :key="cam.id"
                  :camera-id="cam.id"
                  :camera-name="cam.name"
                  :access-type="cam.accessType"
                  :has-sub-stream="cam.hasSubStreamUrl"
                  :initial-profile="wallLayout > 1 && cam.hasSubStreamUrl ? 'sub' : 'main'"
                  :compact="wallLayout > 1"
                />
              </div>
            </div>
          </template>
        </div>
      </template>

      <!-- MODE 3: GLOBAL IOT OVERVIEW MATRIX -->
      <template v-else>
        <div class="wb-overview">
          <div class="wb-ov-card">
            <h4>当前活动告警等级分布</h4>
            <div class="wb-ov-bars">
              <div v-for="lv in levelRows" :key="lv.key" class="wb-ov-bar">
                <div class="wb-ov-bar__meta">
                  <span><i :style="{ background: lv.color }" />{{ lv.name }}</span>
                  <strong>{{ lv.count }} 条</strong>
                </div>
                <div class="wb-ov-bar__track">
                  <div class="wb-ov-bar__fill" :style="{ width: `${lv.percent}%`, background: lv.color }" />
                </div>
              </div>
            </div>
          </div>

          <div class="wb-ov-card">
            <h4>所选时段告警类型 Top 排行</h4>
            <div v-if="alarmTypeRows.length" class="wb-ov-bars">
              <div v-for="t in alarmTypeRows" :key="t.key" class="wb-ov-bar">
                <div class="wb-ov-bar__meta">
                  <span>{{ t.name }}</span>
                  <strong>{{ t.count }} <small>({{ t.share.toFixed(0) }}%)</small></strong>
                </div>
                <div class="wb-ov-bar__track">
                  <div class="wb-ov-bar__fill is-cyan" :style="{ width: `${t.barPercent}%` }" />
                </div>
              </div>
            </div>
            <p v-else class="wb-ov-empty">所选时段暂无告警记录</p>
          </div>

          <div class="wb-ov-card wb-ov-card--wide">
            <h4>所选时段告警处置流转分布</h4>
            <div class="wb-status-tiles">
              <div v-for="st in statusCounts" :key="st.key" class="wb-status-tile">
                <span :style="{ color: st.color }">{{ st.label }}</span>
                <strong>{{ compactCount(st.count) }}</strong>
              </div>
            </div>
          </div>
        </div>
      </template>
    </div>

    <!-- Bottom Tactical Command & Cloud AI Attribution Dock -->
    <div class="wb-dock" :class="{ 'is-alarm-active': Boolean(focusAlarm), 'is-two-col': Boolean(focusAlarm) && !aiEnabled }">
      <template v-if="focusAlarm">
        <!-- Dock Col 1: Focus Alarm Command & Live SLA Timer -->
        <section class="wb-dock__box wb-dock__command">
          <div class="wb-dock__head">
            <strong><AlertTriangle />警情处置台</strong>
            <span class="wb-dock__clock" :class="{ 'is-overdue': focusTiming.breached }">
              <Clock3 />{{ focusTiming.elapsed }}
            </span>
          </div>
          <div class="wb-dock__facts">
            <div>
              <span>告警类型</span>
              <b>{{ alarmType(focusAlarm.alarmType) }}</b>
            </div>
            <div>
              <span>发生时间</span>
              <b>{{ formatTime(focusAlarm.lastTriggeredAt || focusAlarm.firstTriggeredAt) }}</b>
            </div>
            <div class="is-full">
              <span>告警内容</span>
              <b :title="focusHeadline">{{ focusHeadline }}</b>
            </div>
          </div>
          <div class="wb-dock__actions">
            <button
              v-if="canAck && isActiveStatus(focusAlarm.status)"
              type="button"
              class="wb-act-btn is-ack"
              :disabled="ackingId === focusAlarm.alarmId"
              @click="emit('ack', focusAlarm)"
            >
              <Check />{{ ackingId === focusAlarm.alarmId ? '确认中…' : '确认接警' }}
            </button>
            <button
              v-if="canDispose && focusAlarm.status !== 'CLOSED'"
              type="button"
              class="wb-act-btn is-verify"
              @click="emit('open-disposition', focusAlarm)"
            >
              <ClipboardCheck />核实处置
            </button>
            <button
              v-if="can('menu:alarms')"
              type="button"
              class="wb-act-btn"
              @click="emit('navigate', 'alarms', { alarmId: focusAlarm.alarmId })"
            >
              <ExternalLink />详情
            </button>
          </div>
        </section>

        <!-- Dock Col 2: Live Device Telemetry -->
        <section class="wb-dock__box wb-dock__telemetry">
          <div class="wb-dock__head">
            <strong><Cpu />实时遥测快照</strong>
            <small v-if="focusTelemetry?.timestamp">{{ formatTime(focusTelemetry.timestamp) }}</small>
          </div>
          <div v-if="focusTelemetryLoading" class="wb-dock__placeholder">正在同步设备最新遥测…</div>
          <div v-else-if="telemetryEntries.length" class="wb-telem-grid">
            <div v-for="item in telemetryEntries" :key="item.key" class="wb-telem-cell">
              <span :title="item.key">{{ item.key }}</span>
              <strong :title="item.value">{{ item.value }}</strong>
            </div>
          </div>
          <div v-else class="wb-dock__placeholder">暂无该设备最新遥测属性</div>
        </section>

        <!-- Dock Col 3: Cloud AI Diagnosis Summary -->
        <section v-if="aiEnabled" class="wb-dock__box wb-dock__ai">
          <div class="wb-dock__head">
            <strong><Bot />云端 AI 告警归因</strong>
            <span v-if="aiRisk" class="wb-ai-risk" :class="`tone-${aiRisk.tone}`">{{ aiRisk.label }}风险</span>
            <button
              v-else-if="canRunAi && !focusAnalysisLoading"
              type="button"
              class="wb-ai-run"
              @click="emit('run-ai', focusAlarm)"
            >
              <Sparkles />发起研判
            </button>
          </div>

          <div v-if="focusAnalysisLoading" class="wb-ai-progress">
            <div class="wb-ai-progress__meta">
              <span>{{ focusAnalysisProgress?.message || '云端 AI 正在归因分析…' }}</span>
              <b v-if="focusAnalysisProgress?.progress != null">{{ Math.round(focusAnalysisProgress.progress) }}%</b>
            </div>
            <div class="wb-ai-progress__track">
              <div
                class="wb-ai-progress__fill"
                :style="{ width: `${Math.max(12, Math.min(100, Number(focusAnalysisProgress?.progress || 20)))}%` }"
              />
            </div>
          </div>

          <template v-else-if="focusAnalysis?.summary">
            <p class="wb-ai-summary" :title="focusAnalysis.summary">
              <span v-if="focusAnalysis.suspectedFalseAlarm === true" class="wb-ai-false">疑似误报</span>
              {{ focusAnalysis.summary }}
            </p>
            <ul v-if="aiTopCauses.length" class="wb-ai-causes">
              <li v-for="(c, idx) in aiTopCauses" :key="idx">
                <span :title="c.text">{{ idx + 1 }}. {{ c.text }}</span>
                <b v-if="c.confidence">{{ c.confidence }}</b>
              </li>
            </ul>
            <p v-else-if="focusAnalysis.suggestions?.length" class="wb-ai-tip">
              建议：{{ focusAnalysis.suggestions[0] }}
            </p>
          </template>

          <div v-else class="wb-dock__placeholder">
            尚未生成云端 AI 归因分析{{ canRunAi ? '，可点击右上角发起研判' : '' }}。
          </div>
        </section>
      </template>

      <!-- Steady-State Dock when no active alarm -->
      <template v-else>
        <section class="wb-dock__box wb-dock__steady-feed">
          <div class="wb-dock__head">
            <strong><Radio />值守实时事件总线</strong>
            <small>实时监听中</small>
          </div>
          <ul v-if="realtimeLog.length" class="wb-event-stream">
            <li v-for="ev in realtimeLog.slice(0, 5)" :key="ev.id">
              <time>{{ ev.time }}</time>
              <i :class="`dot-${ev.tone}`" />
              <span>{{ ev.text }}</span>
            </li>
          </ul>
          <div v-else class="wb-dock__placeholder">已接入实时事件通道，设备状态变更与警情将在此即时播报。</div>
        </section>

        <section class="wb-dock__box wb-dock__steady-nav">
          <div class="wb-dock__head">
            <strong><ShieldCheck />消控快捷工作台</strong>
            <small>按权限动态裁剪</small>
          </div>
          <div class="wb-quick-links">
            <button v-if="can('menu:alarms')" type="button" @click="emit('navigate', 'alarms')">告警中心</button>
            <button v-if="can('menu:floorplan')" type="button" @click="emit('navigate', 'floorplan')">平面监控</button>
            <button v-if="can('menu:inspection')" type="button" @click="emit('navigate', 'inspection')">智能巡检</button>
            <button v-if="can('menu:hazards')" type="button" @click="emit('navigate', 'hazards')">隐患整改</button>
            <button v-if="can('menu:raw')" type="button" @click="emit('navigate', 'raw')">原始报文</button>
            <button v-if="can('menu:integration')" type="button" @click="emit('navigate', 'integration')">模拟测试</button>
          </div>
        </section>
      </template>
    </div>

    <!-- 平面图摄像头实时监看弹窗（全屏兼容） -->
    <div
      v-if="popupCamera"
      class="wb-inline-modal"
      role="dialog"
      aria-modal="true"
      :aria-label="`实时画面：${popupCamera.name}`"
      @click.self="popupCamera = null"
    >
      <div class="wb-inline-modal__card">
        <header class="wb-inline-modal__head">
          <strong><Video />实时监看 · {{ popupCamera.name }}</strong>
          <button type="button" class="wb-inline-modal__close" aria-label="关闭" @click="popupCamera = null"><X /></button>
        </header>
        <div class="wb-inline-modal__body">
          <p v-if="!mediaConfigured" class="wb-dock__placeholder">未配置流媒体服务（IOT_ZLM_URL），暂无法播放实时画面。</p>
          <CameraPlayer
            v-else
            :camera-id="popupCamera.id"
            :camera-name="popupCamera.name"
            :access-type="popupCamera.accessType"
            :has-sub-stream="popupCamera.hasSubStreamUrl"
            :auto-play="true"
          />
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.wb-stage {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-height: 0;
  flex: 1 1 auto;
}
.wb-stage__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  padding-bottom: 8px;
  border-bottom: 1px solid rgba(56, 189, 248, 0.16);
}
.wb-stage__title {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.wb-stage__dot {
  width: 9px;
  height: 9px;
  border-radius: 50%;
  background: #34d399;
  box-shadow: 0 0 10px #34d399;
  flex-shrink: 0;
}
.wb-stage__dot.is-alarm {
  background: #ff4d5a;
  box-shadow: 0 0 12px #ff4d5a;
  animation: wb-dot-blink 1.2s ease-in-out infinite;
}
@keyframes wb-dot-blink {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0.35;
  }
}
.wb-stage__title-copy {
  display: grid;
  gap: 1px;
  min-width: 0;
}
.wb-stage__title-copy strong {
  font-size: 14px;
  color: #f8fafc;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-stage__title-copy small {
  font-size: 11px;
  color: #8ba5c6;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-stage__modes {
  display: inline-flex;
  gap: 4px;
  padding: 2px;
  border-radius: 6px;
  background: rgba(4, 12, 26, 0.72);
  border: 1px solid rgba(56, 189, 248, 0.22);
}
.wb-stage__modes button {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 10px;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: #8ba5c6;
  font-size: 12px;
  cursor: pointer;
  transition: all 0.15s ease;
}
.wb-stage__modes button svg {
  width: 13px;
  height: 13px;
}
.wb-stage__modes button.active {
  background: linear-gradient(180deg, rgba(14, 165, 233, 0.34), rgba(2, 132, 199, 0.2));
  color: #e0f2fe;
  font-weight: 600;
  box-shadow: inset 0 0 0 1px rgba(56, 189, 248, 0.45);
}
.wb-stage__viewport {
  flex: 1 1 auto;
  min-height: 260px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  overflow: hidden;
}
.wb-mapbar,
.wb-videobar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.wb-mapbar__left,
.wb-mapbar__right,
.wb-videobar__left,
.wb-videobar__right {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.wb-hud-select {
  height: 26px;
  max-width: 240px;
  padding: 0 8px;
  border-radius: 5px;
  border: 1px solid rgba(56, 189, 248, 0.32);
  background: rgba(5, 14, 30, 0.85);
  color: #e0f2fe;
  font-size: 12px;
  outline: none;
  cursor: pointer;
}
.wb-hud-select:focus {
  border-color: #38bdf8;
}
.wb-chip-group {
  display: inline-flex;
  gap: 3px;
}
.wb-chip-group button {
  padding: 2px 7px;
  border-radius: 4px;
  border: 1px solid rgba(56, 189, 248, 0.18);
  background: rgba(6, 16, 34, 0.72);
  color: #9bb4d4;
  font-size: 11px;
  font-variant-numeric: tabular-nums;
  cursor: pointer;
}
.wb-chip-group button.active {
  border-color: #38bdf8;
  background: rgba(56, 189, 248, 0.22);
  color: #f0f9ff;
}
.wb-chip-group button.is-alarm {
  color: #fca5a5;
}
.wb-chip-group button.is-alarm.active {
  border-color: #ff4d5a;
  background: rgba(255, 77, 90, 0.24);
}
.wb-chip-group button.is-online {
  color: #6ee7b7;
}
.wb-chip-group button.is-online.active {
  border-color: #10b981;
  background: rgba(16, 185, 129, 0.22);
}
.wb-mini-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 8px;
  border-radius: 5px;
  border: 1px solid rgba(56, 189, 248, 0.24);
  background: rgba(6, 17, 36, 0.78);
  color: #b7cae3;
  font-size: 11px;
  cursor: pointer;
}
.wb-mini-btn svg {
  width: 12px;
  height: 12px;
}
.wb-mini-btn:hover:not(:disabled) {
  border-color: #38bdf8;
  color: #f0f9ff;
}
.wb-mini-btn.active {
  border-color: #38bdf8;
  background: rgba(56, 189, 248, 0.2);
  color: #7dd3fc;
}
.wb-mini-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.wb-alarm-floors {
  display: flex;
  align-items: center;
  gap: 6px;
  overflow-x: auto;
  padding: 4px 8px;
  border-radius: 5px;
  background: rgba(239, 68, 68, 0.08);
  border: 1px solid rgba(239, 68, 68, 0.26);
}
.wb-alarm-floors__label {
  font-size: 11px;
  color: #fca5a5;
  white-space: nowrap;
  font-weight: 600;
}
.wb-alarm-floors__pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 8px;
  border-radius: 999px;
  border: 1px solid rgba(255, 77, 90, 0.35);
  background: rgba(45, 12, 22, 0.65);
  color: #fecdd3;
  font-size: 11px;
  white-space: nowrap;
  cursor: pointer;
}
.wb-alarm-floors__pill b {
  padding: 0 5px;
  border-radius: 999px;
  background: #ef4444;
  color: #fff;
  font-size: 10px;
}
.wb-alarm-floors__pill.active {
  border-color: #ff4d5a;
  background: rgba(239, 68, 68, 0.34);
  color: #fff;
}
.wb-plan-container {
  position: relative;
  flex: 1 1 auto;
  min-height: 0;
  border-radius: 8px;
  border: 1px solid rgba(56, 189, 248, 0.2);
  background:
    radial-gradient(circle at 50% 45%, rgba(14, 165, 233, 0.08), transparent 65%),
    linear-gradient(rgba(56, 189, 248, 0.04) 1px, transparent 1px),
    linear-gradient(90deg, rgba(56, 189, 248, 0.04) 1px, transparent 1px),
    #040c1b;
  background-size: auto, 28px 28px, 28px 28px, auto;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}
.wb-plan-container.is-loading::after {
  content: '同步态势中…';
  position: absolute;
  top: 10px;
  right: 12px;
  padding: 3px 9px;
  border-radius: 999px;
  background: rgba(4, 12, 28, 0.85);
  border: 1px solid rgba(56, 189, 248, 0.4);
  color: #7dd3fc;
  font-size: 11px;
  pointer-events: none;
}
.wb-plan-scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  cursor: grab;
  display: grid;
  place-items: center;
  padding: 8px;
}
.wb-plan-scroll:active {
  cursor: grabbing;
}
.wb-plan-canvas {
  position: relative;
  min-width: 100%;
}
.wb-plan-canvas.is-fit {
  min-width: 0;
  width: fit-content;
  max-width: 100%;
  max-height: 100%;
  display: inline-flex;
}
.wb-plan-img {
  display: block;
  width: 100%;
  height: auto;
  border-radius: 4px;
  user-select: none;
  transition: filter 0.25s ease;
}
.wb-plan-canvas.is-fit .wb-plan-img {
  width: auto;
  height: auto;
  max-width: 100%;
  max-height: calc(100dvh - 455px);
  min-height: 220px;
}
.wb-plan-img.is-blueprint {
  filter: invert(0.92) hue-rotate(188deg) saturate(1.35) brightness(0.88) contrast(1.08);
}
.wb-marker {
  position: absolute;
  transform: translate(-50%, -50%);
  border: 0;
  background: transparent;
  padding: 0;
  cursor: pointer;
  z-index: 2;
}
.wb-marker:hover,
.wb-marker.is-selected,
.wb-marker.is-focus {
  z-index: 6;
}
.wb-marker__core {
  display: grid;
  place-items: center;
  width: 14px;
  height: 14px;
  border-radius: 50%;
  border: 2px solid #e2e8f0;
  background: #64748b;
  box-shadow: 0 0 8px rgba(0, 0, 0, 0.65);
}
.wb-marker__core svg {
  width: 11px;
  height: 11px;
  color: #fff;
}
.wb-marker.is-online .wb-marker__core {
  background: #10b981;
  box-shadow: 0 0 10px rgba(16, 185, 129, 0.75);
}
.wb-marker.is-offline .wb-marker__core {
  background: #475569;
  border-color: #94a3b8;
}
.wb-marker.is-alarm .wb-marker__core {
  width: 22px;
  height: 22px;
  background: #ef4444;
  border-color: #fff;
  box-shadow: 0 0 16px rgba(239, 68, 68, 0.95);
}
.wb-marker.is-focus .wb-marker__core {
  width: 24px;
  height: 24px;
  border-color: #fef08a;
  box-shadow: 0 0 0 3px rgba(250, 204, 21, 0.45), 0 0 20px rgba(239, 68, 68, 0.95);
}
.wb-marker.is-camera .wb-marker__core {
  width: 22px;
  height: 22px;
  border-radius: 6px;
  background: #0284c7;
  border-color: #bae6fd;
  box-shadow: 0 0 12px rgba(14, 165, 233, 0.8);
}
.wb-marker.is-camera.is-offline .wb-marker__core {
  background: #334155;
  border-color: #94a3b8;
}
.wb-marker__wave {
  position: absolute;
  inset: -12px;
  border-radius: 50%;
  border: 2px solid rgba(255, 77, 90, 0.85);
  animation: wb-radar-ping 1.6s cubic-bezier(0, 0, 0.2, 1) infinite;
  pointer-events: none;
}
@keyframes wb-radar-ping {
  0% {
    transform: scale(0.45);
    opacity: 1;
  }
  100% {
    transform: scale(2.1);
    opacity: 0;
  }
}
.wb-marker__tag {
  position: absolute;
  left: 50%;
  top: calc(100% + 4px);
  transform: translateX(-50%);
  padding: 1px 6px;
  border-radius: 3px;
  background: rgba(4, 12, 27, 0.86);
  border: 1px solid rgba(56, 189, 248, 0.3);
  color: #e2e8f0;
  font-size: 10px;
  white-space: nowrap;
  max-width: 120px;
  overflow: hidden;
  text-overflow: ellipsis;
  opacity: 0;
  pointer-events: none;
  transition: opacity 0.15s ease;
}
.wb-marker:hover .wb-marker__tag,
.wb-marker.is-alarm .wb-marker__tag,
.wb-marker.is-focus .wb-marker__tag,
.wb-marker.is-selected .wb-marker__tag {
  opacity: 1;
}
.wb-marker.is-alarm .wb-marker__tag {
  border-color: rgba(255, 77, 90, 0.65);
  background: rgba(69, 10, 20, 0.92);
  color: #fecdd3;
}
.wb-matrix-wrap {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: 10px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.wb-matrix-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
  border-radius: 6px;
  background: rgba(14, 165, 233, 0.1);
  border: 1px solid rgba(56, 189, 248, 0.24);
  font-size: 11px;
  color: #bae6fd;
}
.wb-matrix-banner button {
  border: 0;
  background: transparent;
  color: #38bdf8;
  font-size: 11px;
  cursor: pointer;
  white-space: nowrap;
}
.wb-point-matrix {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(156px, 1fr));
  gap: 8px;
}
.wb-pt-tile {
  text-align: left;
  padding: 8px 9px;
  border-radius: 6px;
  border: 1px solid rgba(56, 189, 248, 0.18);
  background: rgba(10, 23, 46, 0.85);
  color: #e2e8f0;
  cursor: pointer;
  display: grid;
  gap: 3px;
}
.wb-pt-tile:hover {
  border-color: #38bdf8;
}
.wb-pt-tile.is-alarm {
  border-color: rgba(255, 77, 90, 0.6);
  background: rgba(68, 15, 28, 0.55);
}
.wb-pt-tile.is-focus {
  box-shadow: 0 0 0 1px #fbbf24;
}
.wb-pt-tile__top {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 12px;
}
.wb-pt-tile__top strong {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-pt-tile__top span {
  font-size: 10px;
  color: #8ba5c6;
  flex-shrink: 0;
}
.wb-pt-tile__dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: #64748b;
  flex-shrink: 0;
}
.wb-pt-tile.is-online .wb-pt-tile__dot {
  background: #10b981;
}
.wb-pt-tile.is-alarm .wb-pt-tile__dot {
  background: #ff4d5a;
}
.wb-pt-tile__cam-icon {
  width: 12px;
  height: 12px;
  color: #38bdf8;
  flex-shrink: 0;
}
.wb-pt-tile small {
  font-size: 10px;
  color: #6e88ab;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-pt-tile p {
  margin: 0;
  font-size: 11px;
  color: #fda4af;
}
.wb-point-hud {
  position: absolute;
  left: 10px;
  bottom: 10px;
  z-index: 8;
  width: min(290px, calc(100% - 20px));
  padding: 10px 12px;
  border-radius: 8px;
  background: rgba(5, 14, 30, 0.94);
  border: 1px solid rgba(56, 189, 248, 0.45);
  box-shadow: 0 10px 28px rgba(0, 0, 0, 0.6);
  display: grid;
  gap: 6px;
}
.wb-point-hud__head {
  display: flex;
  align-items: center;
  gap: 6px;
}
.wb-point-hud__head strong {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 13px;
  color: #f8fafc;
}
.wb-point-hud__badge {
  padding: 1px 6px;
  border-radius: 4px;
  font-size: 10px;
  background: rgba(100, 116, 139, 0.25);
  color: #cbd5e1;
}
.wb-point-hud__badge.is-online {
  background: rgba(16, 185, 129, 0.2);
  color: #6ee7b7;
}
.wb-point-hud__badge.is-alarm {
  background: rgba(239, 68, 68, 0.25);
  color: #fca5a5;
}
.wb-point-hud__close {
  border: 0;
  background: transparent;
  color: #94a3b8;
  cursor: pointer;
  display: grid;
  place-items: center;
  padding: 2px;
}
.wb-point-hud__close svg {
  width: 14px;
  height: 14px;
}
.wb-point-hud__meta {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 12px;
  font-size: 11px;
  color: #8ba5c6;
}
.wb-point-hud__alarm {
  margin: 0;
  font-size: 11.5px;
  color: #fda4af;
}
.wb-point-hud__acts {
  display: flex;
  gap: 6px;
}
.wb-stage-empty {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
  gap: 8px;
  padding: 24px 16px;
  color: #8ba5c6;
}
.wb-stage-empty.is-compact {
  min-height: 140px;
}
.wb-stage-empty__icon {
  width: 36px;
  height: 36px;
  color: #38bdf8;
  opacity: 0.75;
}
.wb-stage-empty strong {
  font-size: 14px;
  color: #e2e8f0;
}
.wb-stage-empty p {
  margin: 0;
  font-size: 12px;
  max-width: 380px;
  line-height: 1.5;
}
.wb-stage-empty__acts {
  display: flex;
  gap: 8px;
  margin-top: 4px;
}
.wb-cta-btn {
  padding: 6px 14px;
  border-radius: 5px;
  border: 1px solid rgba(56, 189, 248, 0.55);
  background: rgba(14, 165, 233, 0.24);
  color: #e0f2fe;
  font-size: 12px;
  cursor: pointer;
}
.wb-cta-btn.is-ghost {
  border-color: rgba(148, 163, 184, 0.35);
  background: transparent;
  color: #cbd5e1;
}
.wb-video-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
}
.wb-video-body :deep(.camera-player__stage) {
  max-height: 310px;
}
.wb-wall-layout {
  display: flex;
  flex-direction: column;
  gap: 8px;
  flex: 1 1 auto;
  min-height: 0;
}
.wb-cam-strip {
  display: flex;
  gap: 6px;
  overflow-x: auto;
  padding-bottom: 2px;
}
.wb-cam-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 9px;
  border-radius: 999px;
  border: 1px solid rgba(56, 189, 248, 0.22);
  background: rgba(5, 14, 30, 0.75);
  color: #9bb4d4;
  font-size: 11px;
  white-space: nowrap;
  cursor: pointer;
}
.wb-cam-pill i {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #10b981;
}
.wb-cam-pill.offline i {
  background: #64748b;
}
.wb-cam-pill.active {
  border-color: #38bdf8;
  background: rgba(56, 189, 248, 0.22);
  color: #f0f9ff;
}
.wb-cam-grid {
  display: grid;
  gap: 8px;
  flex: 1 1 auto;
  align-content: start;
}
.wb-cam-grid.cols-1 {
  grid-template-columns: 1fr;
}
.wb-cam-grid.cols-4 {
  grid-template-columns: repeat(2, minmax(0, 1fr));
}
.wb-overview {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
  align-content: start;
}
.wb-ov-card {
  padding: 12px;
  border-radius: 8px;
  border: 1px solid rgba(56, 189, 248, 0.16);
  background: rgba(5, 14, 30, 0.65);
  display: grid;
  gap: 10px;
}
.wb-ov-card--wide {
  grid-column: 1 / -1;
}
.wb-ov-card h4 {
  margin: 0;
  font-size: 12.5px;
  color: #bae6fd;
  font-weight: 600;
}
.wb-ov-bars {
  display: grid;
  gap: 8px;
}
.wb-ov-bar {
  display: grid;
  gap: 4px;
}
.wb-ov-bar__meta {
  display: flex;
  justify-content: space-between;
  font-size: 11.5px;
  color: #cbd5e1;
}
.wb-ov-bar__meta span {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.wb-ov-bar__meta i {
  width: 7px;
  height: 7px;
  border-radius: 50%;
}
.wb-ov-bar__meta strong {
  font-variant-numeric: tabular-nums;
  color: #f8fafc;
}
.wb-ov-bar__meta small {
  color: #7e98ba;
  font-weight: 400;
}
.wb-ov-bar__track {
  height: 6px;
  border-radius: 999px;
  background: rgba(30, 49, 82, 0.8);
  overflow: hidden;
}
.wb-ov-bar__fill {
  height: 100%;
  border-radius: inherit;
}
.wb-ov-bar__fill.is-cyan {
  background: linear-gradient(90deg, #0284c7, #38bdf8);
}
.wb-ov-empty {
  margin: 0;
  padding: 20px 0;
  text-align: center;
  color: #6e88ab;
  font-size: 12px;
}
.wb-status-tiles {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}
.wb-status-tile {
  padding: 10px 12px;
  border-radius: 6px;
  background: rgba(11, 25, 49, 0.72);
  border: 1px solid rgba(56, 189, 248, 0.14);
  display: grid;
  gap: 4px;
}
.wb-status-tile span {
  font-size: 11px;
  font-weight: 600;
}
.wb-status-tile strong {
  font-size: 22px;
  color: #f8fafc;
  font-variant-numeric: tabular-nums;
}

/* Bottom Tactical Dock */
.wb-dock {
  flex: 0 0 auto;
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
  min-height: 148px;
}
.wb-dock.is-two-col {
  grid-template-columns: 1.15fr 1fr;
}
.wb-dock:not(.is-alarm-active) {
  grid-template-columns: 1.5fr 1fr;
  min-height: 116px;
}
.wb-dock__box {
  padding: 9px 10px;
  border-radius: 7px;
  background: rgba(5, 14, 30, 0.78);
  border: 1px solid rgba(56, 189, 248, 0.18);
  display: flex;
  flex-direction: column;
  gap: 7px;
  min-width: 0;
  overflow: hidden;
}
.wb-dock__command {
  border-color: rgba(255, 77, 90, 0.36);
  background: linear-gradient(155deg, rgba(48, 12, 24, 0.52), rgba(5, 14, 30, 0.85));
}
.wb-dock__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}
.wb-dock__head strong {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 12px;
  color: #e0f2fe;
}
.wb-dock__head strong svg {
  width: 13px;
  height: 13px;
  color: #38bdf8;
}
.wb-dock__command .wb-dock__head strong svg {
  color: #ff6b78;
}
.wb-dock__head small {
  font-size: 10.5px;
  color: #6e88ab;
  font-variant-numeric: tabular-nums;
}
.wb-dock__clock {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 1px 6px;
  border-radius: 4px;
  background: rgba(14, 165, 233, 0.16);
  color: #7dd3fc;
  font-size: 11px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
}
.wb-dock__clock svg {
  width: 11px;
  height: 11px;
}
.wb-dock__clock.is-overdue {
  background: rgba(255, 77, 90, 0.25);
  color: #ff8a93;
}
.wb-dock__facts {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 4px 8px;
  font-size: 11px;
}
.wb-dock__facts > div {
  display: grid;
  gap: 1px;
  min-width: 0;
}
.wb-dock__facts > div.is-full {
  grid-column: 1 / -1;
}
.wb-dock__facts span {
  font-size: 10px;
  color: #7e98ba;
}
.wb-dock__facts b {
  color: #e2e8f0;
  font-weight: 500;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-dock__actions {
  margin-top: auto;
  display: flex;
  gap: 5px;
  flex-wrap: wrap;
}
.wb-act-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 4px 8px;
  border-radius: 5px;
  border: 1px solid rgba(56, 189, 248, 0.3);
  background: rgba(14, 165, 233, 0.14);
  color: #bae6fd;
  font-size: 11px;
  cursor: pointer;
}
.wb-act-btn svg {
  width: 12px;
  height: 12px;
}
.wb-act-btn.is-ack {
  border-color: rgba(16, 185, 129, 0.55);
  background: rgba(16, 185, 129, 0.24);
  color: #a7f3d0;
  font-weight: 600;
}
.wb-act-btn.is-verify {
  border-color: rgba(251, 191, 36, 0.45);
  background: rgba(245, 158, 11, 0.18);
  color: #fde68a;
}
.wb-act-btn:hover:not(:disabled) {
  filter: brightness(1.15);
}
.wb-act-btn:disabled {
  opacity: 0.55;
  cursor: wait;
}
.wb-dock__placeholder {
  flex: 1;
  display: grid;
  place-items: center;
  text-align: center;
  color: #6e88ab;
  font-size: 11.5px;
  padding: 6px;
}
.wb-telem-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 5px;
  overflow-y: auto;
  max-height: 108px;
}
.wb-telem-cell {
  padding: 4px 7px;
  border-radius: 5px;
  background: rgba(12, 28, 56, 0.72);
  border: 1px solid rgba(56, 189, 248, 0.12);
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 6px;
  min-width: 0;
}
.wb-telem-cell span {
  font-size: 10.5px;
  color: #8ba5c6;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-telem-cell strong {
  font-size: 12px;
  color: #38bdf8;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.wb-ai-risk {
  padding: 1px 6px;
  border-radius: 4px;
  font-size: 10.5px;
  font-weight: 700;
}
.wb-ai-risk.tone-critical,
.wb-ai-risk.tone-danger {
  background: rgba(255, 77, 90, 0.22);
  color: #ff8a93;
}
.wb-ai-risk.tone-warning {
  background: rgba(251, 191, 36, 0.2);
  color: #fde047;
}
.wb-ai-risk.tone-info,
.wb-ai-risk.tone-neutral {
  background: rgba(56, 189, 248, 0.18);
  color: #7dd3fc;
}
.wb-ai-run {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 2px 7px;
  border-radius: 4px;
  border: 1px solid rgba(56, 189, 248, 0.45);
  background: rgba(14, 165, 233, 0.2);
  color: #7dd3fc;
  font-size: 11px;
  cursor: pointer;
}
.wb-ai-run svg {
  width: 11px;
  height: 11px;
}
.wb-ai-progress {
  display: grid;
  gap: 6px;
  margin: auto 0;
}
.wb-ai-progress__meta {
  display: flex;
  justify-content: space-between;
  font-size: 11px;
  color: #bae6fd;
}
.wb-ai-progress__track {
  height: 5px;
  border-radius: 999px;
  background: rgba(30, 49, 82, 0.85);
  overflow: hidden;
}
.wb-ai-progress__fill {
  height: 100%;
  background: linear-gradient(90deg, #0ea5e9, #38bdf8);
  transition: width 0.3s ease;
}
.wb-ai-summary {
  margin: 0;
  font-size: 11.5px;
  color: #dce8f8;
  line-height: 1.45;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.wb-ai-false {
  display: inline-block;
  padding: 0 4px;
  margin-right: 4px;
  border-radius: 3px;
  background: rgba(251, 191, 36, 0.2);
  color: #fde047;
  font-size: 10px;
  font-weight: 600;
}
.wb-ai-causes {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 3px;
  min-width: 0;
}
.wb-ai-causes li {
  display: flex;
  justify-content: space-between;
  gap: 6px;
  min-width: 0;
  font-size: 11px;
  color: #9bb4d4;
}
.wb-ai-causes li span {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-ai-causes li b {
  color: #38bdf8;
  font-variant-numeric: tabular-nums;
  flex-shrink: 0;
}
.wb-ai-tip {
  margin: 0;
  font-size: 11px;
  color: #6ee7b7;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-event-stream {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 4px;
  overflow-y: auto;
  max-height: 76px;
}
.wb-event-stream li {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  color: #b7cae3;
}
.wb-event-stream time {
  color: #6e88ab;
  font-variant-numeric: tabular-nums;
  flex-shrink: 0;
}
.wb-event-stream i {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #38bdf8;
  flex-shrink: 0;
}
.wb-event-stream i.dot-danger {
  background: #ff4d5a;
}
.wb-event-stream i.dot-success {
  background: #10b981;
}
.wb-event-stream i.dot-warning {
  background: #fbbf24;
}
.wb-event-stream span {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-quick-links {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 6px;
  margin: auto 0;
}
.wb-quick-links button {
  padding: 6px 4px;
  border-radius: 5px;
  border: 1px solid rgba(56, 189, 248, 0.22);
  background: rgba(12, 28, 56, 0.72);
  color: #bae6fd;
  font-size: 11.5px;
  cursor: pointer;
  transition: all 0.15s ease;
}
.wb-quick-links button:hover {
  border-color: #38bdf8;
  background: rgba(56, 189, 248, 0.22);
  color: #fff;
}

/* Inline fullscreen-compatible modal */
.wb-inline-modal {
  position: absolute;
  inset: 0;
  z-index: 30;
  background: rgba(2, 8, 20, 0.78);
  backdrop-filter: blur(4px);
  display: grid;
  place-items: center;
  padding: 16px;
}
.wb-inline-modal__card {
  width: min(680px, 100%);
  border-radius: 10px;
  background: #0a162c;
  border: 1px solid rgba(56, 189, 248, 0.45);
  box-shadow: 0 20px 50px rgba(0, 0, 0, 0.75);
  overflow: hidden;
}
.wb-inline-modal__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 14px;
  border-bottom: 1px solid rgba(56, 189, 248, 0.2);
}
.wb-inline-modal__head strong {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13.5px;
  color: #f0f9ff;
}
.wb-inline-modal__head strong svg {
  width: 15px;
  height: 15px;
  color: #38bdf8;
}
.wb-inline-modal__close {
  border: 0;
  background: transparent;
  color: #94a3b8;
  cursor: pointer;
  display: grid;
  place-items: center;
}
.wb-inline-modal__body {
  padding: 12px;
}

@media (max-width: 1200px) {
  .wb-dock,
  .wb-dock:not(.is-alarm-active),
  .wb-overview,
  .wb-cam-grid.cols-4 {
    grid-template-columns: 1fr;
  }
  .wb-status-tiles {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
