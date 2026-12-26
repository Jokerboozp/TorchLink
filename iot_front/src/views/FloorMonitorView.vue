<script setup>
import { takeNavigation } from '../router/paths'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { AlertTriangle, Building2, ChevronDown, ChevronRight, Layers, MapPin, RefreshCw, Video } from '@lucide/vue'
import { api, apiBlob, formatTime, isAbort, notifyError } from '../api'
import { alarmLevels, alarmStatuses, alarmType, label, tagType } from '../labels'
import { can, permissionState } from '../permissions'
import { useListLoader } from '../composables/useListLoader'
import { useMediaQuery } from '../composables/useMediaQuery'
import { useRealtime } from '../composables/useRealtime'
import { UiMessage } from '../ui/feedback.js'
import StatusDot from '../components/layout/StatusDot.vue'
import CameraPlayer from '../components/CameraPlayer.vue'

const emit = defineEmits(['navigate'])

const target = takeNavigation()
const zoom = ref(1)
const clampZoom = value => Math.min(4, Math.max(1, Math.round(value * 100) / 100))
function adjustZoom(delta) {
  zoom.value = clampZoom(zoom.value + delta)
}
function resetZoom() {
  zoom.value = 1
}
function onPlanWheel(e) {
  if (!e.ctrlKey && !e.metaKey) return
  e.preventDefault()
  const step = e.deltaY < 0 ? 0.25 : -0.25
  adjustZoom(step)
}
let drag
function startDrag(e) {
  if (e.button !== 0 || e.target.closest('button') || e.pointerType === 'touch') return
  const box = e.currentTarget
  box.setPointerCapture(e.pointerId)
  drag = { x: e.clientX + box.scrollLeft, y: e.clientY + box.scrollTop }
}
function moveDrag(e) {
  if (drag && e.currentTarget.hasPointerCapture(e.pointerId)) e.currentTarget.scrollTo(drag.x - e.clientX, drag.y - e.clientY)
}
const treeLoading = ref(false)
const monitorLoading = ref(false)
const units = ref([])
const buildings = ref([])
const floors = ref([])
const selectedFloorId = ref('')
const expandedUnits = ref(new Set())
const expandedBuildings = ref(new Set())

function toggleUnit(id) {
  const next = new Set(expandedUnits.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  expandedUnits.value = next
}

function toggleBuilding(id) {
  const next = new Set(expandedBuildings.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  expandedBuildings.value = next
}

function collapseAll() {
  expandedUnits.value = new Set()
  expandedBuildings.value = new Set()
}

function expandPathForFloor(floorId) {
  const floor = floors.value.find(f => f.id === floorId)
  if (!floor) return
  const bld = buildings.value.find(b => b.id === floor.buildingId)
  const nextB = new Set(expandedBuildings.value)
  nextB.add(floor.buildingId)
  expandedBuildings.value = nextB
  if (bld?.unitId) {
    const nextU = new Set(expandedUnits.value)
    nextU.add(bld.unitId)
    expandedUnits.value = nextU
  }
}
const statusFilter = ref('ALL')
const monitor = ref(null)
const planUrl = ref('')
let planKey = ''
const planLoading = ref(false)

const selectedPoint = ref(null)
const drawerVisible = ref(false)
const latestLoading = ref(false)
const deviceLatest = ref(null)
const aiSummary = ref(null)
const acking = ref(false)

const isMobile = useMediaQuery('(max-width: 767px)')
const camerasEnabled = computed(() => permissionState.menuEnabled('cameras'))
const showCameraLayer = ref(true)
const floorCameras = ref([])
const cameraMediaConfigured = ref(true)
const activeCamera = ref(null)
const mappedCameras = computed(() => floorCameras.value.filter(c => c.enabled !== false && c.x != null && c.y != null))
const camerasLoader = useListLoader()

async function loadFloorCameras(floorId) {
  if (!camerasEnabled.value || !floorId) {
    floorCameras.value = []
    return
  }
  try {
    const res = await camerasLoader.run(signal => api(`/api/v1/cameras?floorId=${encodeURIComponent(floorId)}`, { signal }))
    if (!res) return
    floorCameras.value = res.items || []
    cameraMediaConfigured.value = res.mediaConfigured !== false
  } catch (e) {
    if (!isAbort(e)) floorCameras.value = []
  }
}

function openCameraLive(cam) {
  activeCamera.value = cam
}

const monitorLoader = useListLoader(monitorLoading)
const planLoader = useListLoader(planLoading)

function releasePlan() {
  planKey = ''
  planLoader.cancel()
  if (planUrl.value) URL.revokeObjectURL(planUrl.value)
  planUrl.value = ''
}

const floorTree = computed(() => {
  const bByUnit = new Map()
  for (const b of buildings.value) {
    const list = bByUnit.get(b.unitId) || []
    list.push(b)
    bByUnit.set(b.unitId, list)
  }
  const fByBld = new Map()
  for (const f of floors.value) {
    const list = fByBld.get(f.buildingId) || []
    list.push(f)
    fByBld.set(f.buildingId, list)
  }
  return units.value.map(u => ({
    ...u,
    buildings: (bByUnit.get(u.id) || []).map(b => ({
      ...b,
      floors: fByBld.get(b.id) || []
    }))
  }))
})

const filteredPoints = computed(() => {
  const list = monitor.value?.points || []
  if (statusFilter.value === 'ALL') return list
  return list.filter(p => p.businessStatus === statusFilter.value)
})

const mappedPoints = computed(() => filteredPoints.value.filter(p => p.x != null && p.y != null))

const markerClass = status => {
  if (status === 'ALARM') return 'marker-alarm'
  if (status === 'ONLINE') return 'marker-online'
  return 'marker-offline'
}

const statusTone = status => {
  if (status === 'ALARM') return 'danger'
  if (status === 'ONLINE') return 'success'
  return 'neutral'
}

const statusText = status => ({ ALARM: '告警中', ONLINE: '在线', OFFLINE: '离线', UNKNOWN: '未知' })[status] || status

async function loadTree() {
  treeLoading.value = true
  try {
    const data = await api('/api/v1/sites')
    units.value = data.units || []
    buildings.value = data.buildings || []
    floors.value = data.floors || []
    if (!selectedFloorId.value && floors.value.length) {
      const preferred = floors.value.find(f => f.id === target.floorId) || floors.value.find(f => f.plan) || floors.value[0]
      selectedFloorId.value = preferred.id
    }
    if (selectedFloorId.value) expandPathForFloor(selectedFloorId.value)
  } catch (e) {
    notifyError(e)
  } finally {
    treeLoading.value = false
  }
}

async function loadFloorMonitor() {
  const id = selectedFloorId.value
  if (!id) {
    monitor.value = null
    floorCameras.value = []
    releasePlan()
    return
  }
  void loadFloorCameras(id)
  try {
    const data = await monitorLoader.run(signal => api(`/api/v1/sites/floors/${encodeURIComponent(id)}/monitor`, { signal }))
    monitor.value = data
    if (target.pointId) {
      const point = data.points?.find(p => p.id === target.pointId)
      if (point) {
        delete target.pointId
        // 从告警中心「平面定位」跳入时：高亮定位目标点位但不自动弹出遮挡右侧平面图的抽屉，
        // 方便用户直接看清设备在平面图上的精确位置，再按需点击「查看详情」。
        selectedPoint.value = point
        drawerVisible.value = false
        void focusSelectedElements()
      }
    }
    if (selectedPoint.value) {
      const updated = (data.points || []).find(p => p.id === selectedPoint.value.id)
      if (updated) {
        if (drawerVisible.value && updated.topAlarm?.alarmId !== selectedPoint.value.topAlarm?.alarmId) void openPoint(updated)
        selectedPoint.value = updated
      } else {
        drawerVisible.value = false
        selectedPoint.value = null
      }
    }
    if (data.floor?.hasPlan) {
      const key = id + ':' + data.floor.version
      if (planKey !== key) await loadFloorPlan(id, key)
    } else {
      releasePlan()
    }
  } catch (e) {
    if (!isAbort(e)) notifyError(e)
  }
}

async function loadFloorPlan(floorId, key) {
  releasePlan()
  try {
    const blob = await planLoader.run(signal => apiBlob(`/api/v1/sites/floors/${encodeURIComponent(floorId)}/plan`, { signal }))
    planUrl.value = URL.createObjectURL(blob)
    planKey = key
    if (selectedPoint.value) void focusSelectedElements()
  } catch (e) {
    if (!isAbort(e)) {
      releasePlan()
      notifyError(e)
    }
  }
}

async function focusSelectedElements() {
  await nextTick()
  document.querySelector('.tree-floor-btn.active')?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
  document.querySelector('.plan-marker.selected')?.scrollIntoView({ block: 'center', inline: 'center', behavior: 'smooth' })
}

const currentFloorPath = computed(() =>
  monitor.value?.floor
    ? [monitor.value.floor.unitName, monitor.value.floor.buildingName, monitor.value.floor.name].filter(Boolean).join(' · ')
    : ''
)

const detailsLoader = useListLoader(latestLoading)
async function openPoint(point) {
  selectedPoint.value = point
  deviceLatest.value = null
  aiSummary.value = null
  drawerVisible.value = true
  try {
    const [latest, analysis] = await detailsLoader.run(signal =>
      Promise.all([
        api(`/api/v1/devices/${encodeURIComponent(point.deviceId)}/latest`, { signal }).catch(e => {
          if (e.status !== 404) throw e
          return null
        }),
        point.topAlarm && can('menu:ai')
          ? api(`/api/v1/ai/alarm-analysis/${encodeURIComponent(point.topAlarm.alarmId)}`, { signal }).catch(() => null)
          : null
      ])
    )
    deviceLatest.value = latest
    aiSummary.value = analysis
  } catch (e) {
    if (!isAbort(e)) notifyError(e)
  }
}

async function ackTopAlarm() {
  const alarmId = selectedPoint.value?.topAlarm?.alarmId
  if (!alarmId || acking.value) return
  acking.value = true
  try {
    await api(`/api/v1/alarms/${encodeURIComponent(alarmId)}/actions`, {
      method: 'POST',
      body: JSON.stringify({ action: 'ACKED' })
    })
    UiMessage.success('告警已确认')
    await loadFloorMonitor()
  } catch (e) {
    notifyError(e)
  } finally {
    acking.value = false
  }
}

watch(selectedFloorId, id => {
  if (id) expandPathForFloor(id)
  detailsLoader.cancel()
  drawerVisible.value = false
  selectedPoint.value = null
  monitor.value = null
  zoom.value = 1
  releasePlan()
  void loadFloorMonitor()
})

useRealtime(
  ['alarm', 'state', 'refresh'],
  events => {
    if (!selectedFloorId.value) return
    if (!events.some(e => e.kind === 'alarm' || !e.deviceId || monitor.value?.points?.some(p => p.deviceId === e.deviceId))) return
    if (monitorLoading.value) return false
    void loadFloorMonitor()
    if (drawerVisible.value && selectedPoint.value) void openPoint(selectedPoint.value)
  },
  { debounce: 350 }
)

onMounted(loadTree)

onBeforeUnmount(() => {
  monitorLoader.cancel()
  planLoader.cancel()
  camerasLoader.cancel()
  releasePlan()
})
</script>

<template>
  <div class="floor-monitor-page">
    <aside class="floor-sidebar surface-card" v-loading="treeLoading">
      <div class="sidebar-head">
        <strong>楼层导航</strong>
        <div class="sidebar-head-actions">
          <ui-button v-if="expandedUnits.size || expandedBuildings.size" size="small" @click="collapseAll">全部收起</ui-button>
          <ui-button v-permission="'menu:sites'" size="small" plain type="primary" @click="emit('navigate', 'sites')">点位维护</ui-button>
        </div>
      </div>
      <div v-if="!floorTree.length && !treeLoading" class="sidebar-empty">
        <p>尚未维护单位、建筑和楼层。</p>
        <ui-button v-permission="'menu:sites'" size="small" type="primary" @click="emit('navigate', 'sites')">前往单位建筑配置</ui-button>
      </div>
      <div v-else class="tree-scroll">
        <div v-for="u in floorTree" :key="u.id" class="tree-unit">
          <button
            type="button"
            class="tree-toggle-btn tree-unit-title"
            :aria-expanded="expandedUnits.has(u.id)"
            @click="toggleUnit(u.id)"
          >
            <ChevronDown v-if="expandedUnits.has(u.id)" class="tree-caret" />
            <ChevronRight v-else class="tree-caret" />
            <Building2 class="tree-icon" />
            <span class="tree-label">{{ u.name }}</span>
            <small class="tree-count">{{ u.buildings.length }} 栋</small>
          </button>
          <template v-if="expandedUnits.has(u.id)">
            <div v-for="b in u.buildings" :key="b.id" class="tree-building">
              <button
                type="button"
                class="tree-toggle-btn tree-building-title"
                :aria-expanded="expandedBuildings.has(b.id)"
                @click="toggleBuilding(b.id)"
              >
                <ChevronDown v-if="expandedBuildings.has(b.id)" class="tree-caret" />
                <ChevronRight v-else class="tree-caret" />
                <Layers class="tree-icon" />
                <span class="tree-label">{{ b.name }}</span>
                <small class="tree-count">{{ b.floors.length }} 层</small>
              </button>
              <template v-if="expandedBuildings.has(b.id)">
                <button
                  v-for="f in b.floors"
                  :key="f.id"
                  type="button"
                  class="tree-floor-btn"
                  :class="{ active: f.id === selectedFloorId }"
                  @click="selectedFloorId = f.id"
                >
                  <span>{{ f.name }}</span>
                  <small v-if="monitor?.floorCounts?.[f.id]">{{ monitor.floorCounts[f.id] }} 条告警</small
                  ><small v-else-if="f.plan">有图</small>
                </button>
              </template>
            </div>
          </template>
        </div>
      </div>
    </aside>

    <section class="floor-stage surface-card" v-loading="monitorLoading">
      <div class="stage-toolbar">
        <div class="stage-title">
          <strong>{{
            monitor?.floor
              ? [monitor.floor.unitName, monitor.floor.buildingName, monitor.floor.name].filter(Boolean).join(' · ')
              : '请选择楼层'
          }}</strong>
          <div v-if="monitor?.summary" class="summary-chips">
            <button type="button" class="chip" :class="{ 'is-active': statusFilter === 'ALL' }" @click="statusFilter = 'ALL'">
              共 {{ monitor.summary.total }} 点位
            </button>
            <button type="button" class="chip chip-alarm" :class="{ 'is-active': statusFilter === 'ALARM' }" @click="statusFilter = 'ALARM'">
              告警 {{ monitor.summary.alarm }}
            </button>
            <button type="button" class="chip chip-online" :class="{ 'is-active': statusFilter === 'ONLINE' }" @click="statusFilter = 'ONLINE'">
              在线 {{ monitor.summary.online }}
            </button>
            <button type="button" class="chip chip-offline" :class="{ 'is-active': statusFilter === 'OFFLINE' }" @click="statusFilter = 'OFFLINE'">
              离线 {{ monitor.summary.offline }}
            </button>
            <button
              v-if="monitor.summary.unknown"
              type="button"
              class="chip chip-unknown"
              :class="{ 'is-active': statusFilter === 'UNKNOWN' }"
              @click="statusFilter = 'UNKNOWN'"
            >
              未知 {{ monitor.summary.unknown }}
            </button>
            <button
              v-if="camerasEnabled && floorCameras.length"
              type="button"
              class="chip chip-camera"
              :class="{ 'is-active': showCameraLayer }"
              @click="showCameraLayer = !showCameraLayer"
            >
              摄像头 {{ floorCameras.length }}
            </button>
          </div>
        </div>
        <div class="stage-controls">
          <template v-if="planUrl">
            <ui-button size="small" :disabled="zoom <= 1" title="缩小（支持 Ctrl + 滚轮缩放）" @click="adjustZoom(-0.5)">缩小</ui-button>
            <ui-button size="small" :disabled="zoom === 1" title="重置为 100%（支持 Ctrl + 滚轮缩放）" @click="resetZoom">{{ Math.round(zoom * 100) }}%</ui-button>
            <ui-button size="small" :disabled="zoom >= 4" title="放大（支持 Ctrl + 滚轮缩放）" @click="adjustZoom(0.5)">放大</ui-button>
          </template>
          <ui-button size="small" :loading="monitorLoading" @click="loadFloorMonitor"><RefreshCw />刷新</ui-button>
        </div>
      </div>

      <div v-if="selectedPoint" class="located-banner" role="status">
        <div class="located-banner__info">
          <MapPin class="located-banner__icon" />
          <div class="located-banner__copy">
            <strong>已定位：{{ selectedPoint.name || selectedPoint.deviceName || selectedPoint.deviceId }}</strong>
            <span class="located-banner__meta">
              {{ [currentFloorPath, selectedPoint.deviceName, selectedPoint.deviceId].filter(Boolean).join(' · ') }}
            </span>
          </div>
          <StatusDot :tone="statusTone(selectedPoint.businessStatus)" :label="statusText(selectedPoint.businessStatus)" />
        </div>
        <div class="located-banner__actions">
          <ui-button v-if="!drawerVisible" size="small" plain type="primary" @click="openPoint(selectedPoint)">查看详情</ui-button>
          <ui-button
            size="small"
            @click="
              () => {
                selectedPoint = null
                drawerVisible = false
              }
            "
            >取消定位</ui-button
          >
        </div>
      </div>

      <div v-if="!selectedFloorId" class="stage-empty">
        <ui-empty description="在左侧选择一个楼层查看实时设备态势" />
      </div>

      <div
        v-else-if="planUrl"
        class="plan-canvas-wrap"
        @pointerdown="startDrag"
        @pointermove="moveDrag"
        @lostpointercapture="drag = null"
        @wheel="onPlanWheel"
        v-loading="planLoading"
      >
        <div class="plan-canvas" :style="{ width: zoom * 100 + '%' }">
          <img draggable="false" :src="planUrl" alt="楼层平面图" class="plan-image" />
          <button
            v-for="pt in mappedPoints"
            :key="pt.id"
            type="button"
            class="plan-marker"
            :class="[markerClass(pt.businessStatus), { selected: selectedPoint?.id === pt.id }]"
            :style="{ left: `${pt.x * 100}%`, top: `${pt.y * 100}%` }"
            :title="`${pt.name || pt.deviceName || pt.deviceId} (${statusText(pt.businessStatus)})`"
            @click="openPoint(pt)"
          >
            <AlertTriangle v-if="pt.businessStatus === 'ALARM'" class="marker-svg" />
            <MapPin v-else class="marker-svg" />
            <span class="marker-label">{{ pt.name || pt.deviceName || pt.deviceId }}</span>
          </button>
          <template v-if="camerasEnabled && showCameraLayer">
            <button
              v-for="cam in mappedCameras"
              :key="`cam-${cam.id}`"
              type="button"
              class="plan-marker marker-camera"
              :class="{ 'is-offline': cam.status === 'offline' }"
              :style="{ left: `${cam.x * 100}%`, top: `${cam.y * 100}%` }"
              :title="`点击播放实时画面：${cam.name}`"
              @click.stop="openCameraLive(cam)"
            >
              <Video class="marker-svg" />
              <span class="marker-label">{{ cam.name }}</span>
            </button>
          </template>
        </div>
      </div>

      <div v-else class="point-grid-wrap">
        <p class="muted-note">该楼层暂未上传平面图，已自动切换为实时点位状态墙（可在“单位建筑”中上传平面图并标注坐标）。</p>
        <div v-if="!filteredPoints.length" class="stage-empty">
          <ui-empty description="当前筛选条件下暂无设备点位" />
        </div>
        <div v-else class="point-grid">
          <button
            v-for="pt in filteredPoints"
            :key="pt.id"
            type="button"
            class="point-card"
            :class="[markerClass(pt.businessStatus), { selected: selectedPoint?.id === pt.id }]"
            @click="openPoint(pt)"
          >
            <div class="point-card-head">
              <strong>{{ pt.name || pt.deviceName || pt.deviceId }}</strong>
              <StatusDot :tone="statusTone(pt.businessStatus)" :label="statusText(pt.businessStatus)" />
            </div>
            <small class="point-card-id">{{ pt.deviceId }}</small>
            <p v-if="pt.topAlarm" class="point-card-alarm">
              {{ alarmType(pt.topAlarm.alarmType) }} · {{ label(alarmLevels, pt.topAlarm.alarmLevel) }}
            </p>
          </button>
          <button
            v-for="cam in showCameraLayer ? floorCameras : []"
            :key="`card-cam-${cam.id}`"
            type="button"
            class="point-card point-card--camera"
            @click="openCameraLive(cam)"
          >
            <div class="point-card-head">
              <strong><Video class="camera-inline-icon" />{{ cam.name }}</strong>
              <ui-tag size="small" round type="primary">摄像头</ui-tag>
            </div>
            <small class="point-card-id">{{ cam.accessType === 'gb28181' ? 'GB/T 28181' : String(cam.accessType || '').toUpperCase() }}</small>
          </button>
        </div>
      </div>
    </section>

    <aside v-if="drawerVisible && selectedPoint" class="floor-detail-panel surface-card" aria-label="点位详情">
      <div class="detail-panel-head">
        <h3>{{ selectedPoint.name || selectedPoint.deviceName || selectedPoint.deviceId }}</h3>
        <button type="button" class="ui-dialog__close" aria-label="关闭点位详情" @click="drawerVisible = false">×</button>
      </div>
      <div class="detail-panel-body">
        <div class="detail-hero">
          <div class="detail-hero__head">
            <div class="detail-hero__title">
              <strong>{{ selectedPoint.deviceName || selectedPoint.name || selectedPoint.deviceId }}</strong>
              <small>{{ selectedPoint.deviceId }}</small>
            </div>
            <StatusDot :tone="statusTone(selectedPoint.businessStatus)" :label="statusText(selectedPoint.businessStatus)" />
          </div>
          <dl class="detail-kv">
            <div>
              <dt>所在位置</dt>
              <dd>{{ [currentFloorPath, selectedPoint.name].filter(Boolean).join(' · ') || '—' }}</dd>
            </div>
            <div>
              <dt>最后上报</dt>
              <dd>{{ selectedPoint.lastSeenAt ? formatTime(selectedPoint.lastSeenAt) : '—' }}</dd>
            </div>
          </dl>
        </div>

        <div v-if="selectedPoint.topAlarm" class="detail-block detail-block--alarm top-gap">
          <div class="detail-block-head">
            <strong>当前最高等级活动告警（共 {{ selectedPoint.activeAlarmCount }} 条）</strong>
            <ui-tag
              :type="tagType(selectedPoint.topAlarm.alarmLevel)"
              :class="{ 'tag-critical': String(selectedPoint.topAlarm.alarmLevel || '').toUpperCase() === 'CRITICAL' }"
              size="small"
              round
              >{{ label(alarmLevels, selectedPoint.topAlarm.alarmLevel) }}</ui-tag
            >
          </div>
          <p class="alarm-content">{{ alarmType(selectedPoint.topAlarm.alarmType) }}：{{ selectedPoint.topAlarm.content || '—' }}</p>
          <small class="muted-note">
            状态：{{ label(alarmStatuses, selectedPoint.topAlarm.status) }} · 触发时间：{{
              formatTime(selectedPoint.topAlarm.lastTriggeredAt)
            }}
          </small>
          <div class="detail-actions top-gap">
            <ui-button
              v-if="selectedPoint.topAlarm.status === 'ACTIVE'"
              v-permission="'POST /api/v1/alarms/:id/actions'"
              size="small"
              type="primary"
              :loading="acking"
              @click="ackTopAlarm"
              >确认告警</ui-button
            >
            <ui-button size="small" @click="emit('navigate', 'alarms', { alarmId: selectedPoint.topAlarm.alarmId })">{{
              can('menu:ai') ? '进入告警详情与 AI 研判' : '进入告警详情'
            }}</ui-button>
          </div>
        </div>

        <div v-if="aiSummary?.summary" class="detail-block top-gap">
          <strong>云端 AI 归因摘要</strong>
          <p class="alarm-content">{{ aiSummary.summary }}</p>
        </div>

        <div class="detail-block top-gap" v-loading="latestLoading">
          <strong>最新遥测属性</strong>
          <div
            v-if="deviceLatest?.properties && Object.keys(deviceLatest.properties).length"
            class="telemetry-grid top-gap"
          >
            <div v-for="(val, key) in deviceLatest.properties" :key="key" class="telemetry-item">
              <span class="telemetry-item__key" :title="String(key)">{{ key }}</span>
              <strong class="telemetry-item__val">{{ val }}</strong>
            </div>
          </div>
          <p v-else class="muted-note">暂无最新遥测属性</p>
        </div>
      </div>
      <div class="drawer-footer-actions">
        <ui-button @click="drawerVisible = false">关闭</ui-button>
        <ui-button type="primary" @click="emit('navigate', 'devices', { deviceId: selectedPoint.deviceId })">查看设备详情</ui-button>
      </div>
    </aside>

    <ui-dialog
      :model-value="Boolean(activeCamera)"
      :title="activeCamera ? `实时监控 · ${activeCamera.name}` : '实时监控'"
      width="min(760px, 94vw)"
      @update:model-value="v => !v && (activeCamera = null)"
    >
      <template v-if="activeCamera">
        <div v-if="!cameraMediaConfigured" class="muted-note">
          当前未配置流媒体服务（<code>IOT_ZLM_URL</code>），启动视频服务后即可直接查看实时画面。
        </div>
        <CameraPlayer
          v-else
          :camera-id="activeCamera.id"
          :camera-name="activeCamera.name"
          :access-type="activeCamera.accessType"
          :has-sub-stream="activeCamera.hasSubStreamUrl"
          :initial-profile="isMobile && activeCamera.hasSubStreamUrl ? 'sub' : 'main'"
          :auto-play="true"
          :compact="isMobile"
        />
      </template>
      <template #footer>
        <ui-button @click="activeCamera = null">关闭</ui-button>
        <ui-button v-if="can('menu:cameras')" plain type="primary" @click="emit('navigate', 'cameras')">进入视频监控中心</ui-button>
      </template>
    </ui-dialog>
  </div>
</template>

<style scoped>
.floor-monitor-page {
  display: grid;
  grid-template-columns: 248px minmax(0, 1fr);
  gap: 14px;
  align-items: start;
}
.floor-monitor-page:has(.floor-detail-panel) {
  grid-template-columns: 240px minmax(0, 1fr) 380px;
}
.floor-sidebar {
  padding: 14px;
  display: flex;
  flex-direction: column;
  gap: 10px;
  max-height: calc(100vh - 140px);
}
.sidebar-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}
.sidebar-head > strong {
  white-space: nowrap;
  flex-shrink: 0;
}
.sidebar-head-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}
.tree-scroll {
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.tree-toggle-btn {
  width: 100%;
  border: 0;
  background: transparent;
  padding: 5px 6px;
  border-radius: 6px;
  cursor: pointer;
  text-align: left;
  transition: background-color 0.15s ease;
}
.tree-toggle-btn:hover {
  background: var(--surface-hover);
}
.tree-unit-title,
.tree-building-title {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 13px;
  font-weight: 600;
  color: var(--text-strong);
}
.tree-label {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tree-count {
  flex: none;
  font-size: 11px;
  font-weight: 400;
  color: var(--text-subtle);
}
.tree-caret {
  width: 14px;
  height: 14px;
  flex: none;
  color: var(--text-subtle);
}
.tree-building {
  margin-left: 12px;
  margin-top: 3px;
  display: flex;
  flex-direction: column;
  gap: 3px;
}
.tree-building-title {
  font-weight: 500;
  color: var(--text-muted);
}
.tree-icon {
  width: 14px;
  height: 14px;
  flex: none;
}
.tree-floor-btn {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 6px 10px;
  margin-left: 10px;
  border: 1px solid transparent;
  border-radius: 6px;
  background: transparent;
  color: var(--text);
  cursor: pointer;
  text-align: left;
  font-size: 13px;
}
.tree-floor-btn:hover {
  background: var(--surface-hover);
}
.tree-floor-btn.active {
  border-color: var(--primary-border);
  background: var(--primary-soft);
  color: var(--primary-text);
  font-weight: 600;
}
.floor-stage {
  padding: 16px;
  min-height: 520px;
  min-width: 0;
}
.floor-detail-panel {
  display: flex;
  flex-direction: column;
  max-height: calc(100vh - 140px);
  overflow: hidden;
  border-color: var(--border-strong);
  box-shadow: var(--shadow-sm);
}
.detail-panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--border);
  background: var(--surface-muted);
}
.detail-panel-head h3 {
  margin: 0;
  color: var(--text-strong);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.detail-panel-body {
  flex: 1 1 auto;
  min-height: 0;
  padding: 14px 16px;
  overflow-y: auto;
}
.stage-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}
.stage-title {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.summary-chips {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}
.chip {
  font-size: 12px;
  padding: 3px 10px;
  border-radius: 999px;
  border: 1px solid var(--border-strong);
  background: var(--surface);
  color: var(--text-secondary);
  cursor: pointer;
  transition:
    border-color 0.15s ease,
    box-shadow 0.15s ease,
    background-color 0.15s ease;
}
.chip:hover {
  border-color: var(--border-hover);
}
.chip.is-active {
  border-color: var(--primary);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--primary) 24%, transparent);
  font-weight: 600;
}
.chip-alarm {
  background: var(--danger-soft);
  border-color: var(--danger-border);
  color: var(--danger-text);
  font-weight: 600;
}
.chip-online {
  background: var(--success-soft);
  border-color: var(--success-border);
  color: var(--success-text);
}
.chip-offline {
  background: var(--offline-soft);
  border-color: var(--offline-border);
  color: var(--offline-text);
}
.chip-unknown {
  background: var(--warning-soft);
  border-color: var(--warning-border);
  color: var(--warning-text);
}
.chip-camera {
  background: var(--primary-soft);
  border-color: var(--primary-border);
  color: var(--primary-text);
}
.marker-camera {
  background: #2563eb;
  z-index: 6;
}
.marker-camera.is-offline {
  background: #64748b;
}
.point-card--camera {
  border-left-color: #2563eb;
}
.camera-inline-icon {
  width: 14px;
  height: 14px;
  vertical-align: -2px;
  margin-right: 4px;
  color: #2563eb;
}
.drawer-footer-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
  padding: 12px 16px;
  border-top: 1px solid var(--border);
  background: var(--surface-muted);
}
.stage-controls {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.plan-canvas-wrap {
  max-height: calc(100vh - 220px);
  cursor: grab;
  overflow: auto;
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-md);
  background: var(--surface-sunken);
}
.plan-canvas {
  position: relative;
  width: 100%;
}
.plan-image {
  display: block;
  width: 100%;
  height: auto;
}
.plan-marker {
  position: absolute;
  transform: translate(-50%, -50%);
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 3px 8px;
  border-radius: 999px;
  border: 2px solid #ffffff;
  color: #ffffff;
  font-size: 12px;
  cursor: pointer;
  box-shadow:
    0 0 0 1.5px rgba(15, 23, 42, 0.45),
    var(--shadow-sm);
  white-space: nowrap;
}
.marker-online {
  background: var(--success);
}
.marker-offline {
  background: var(--offline);
}
.marker-alarm {
  background: var(--danger);
  z-index: 5;
  animation: marker-pulse 1.5s infinite;
}
.plan-marker.selected {
  transform: translate(-50%, -50%) scale(1.12);
  box-shadow:
    0 0 0 3px var(--primary),
    var(--shadow-lg);
  font-weight: var(--font-weight-semibold);
  z-index: 10;
  animation: marker-selected-pulse 1.4s ease-out infinite;
}
.located-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: var(--space-3);
  margin-bottom: 12px;
  padding: 10px 14px;
  background: var(--primary-soft);
  border: 1px solid var(--primary-border);
  border-radius: var(--radius-md);
}
.located-banner__info {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  min-width: 0;
  flex: 1 1 200px;
}
.located-banner__icon {
  width: 18px;
  height: 18px;
  flex: none;
  color: var(--primary);
}
.located-banner__copy {
  display: grid;
  gap: 2px;
  min-width: 0;
}
.located-banner__copy strong {
  color: var(--text-strong);
  font-size: var(--font-size-sm);
}
.located-banner__meta {
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  overflow-wrap: anywhere;
}
.located-banner__actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex: none;
}
@keyframes marker-selected-pulse {
  0% {
    box-shadow:
      0 0 0 3px var(--primary),
      0 0 0 3px color-mix(in srgb, var(--primary) 65%, transparent);
  }
  70% {
    box-shadow:
      0 0 0 3px var(--primary),
      0 0 0 14px color-mix(in srgb, var(--primary) 0%, transparent);
  }
  100% {
    box-shadow:
      0 0 0 3px var(--primary),
      0 0 0 3px color-mix(in srgb, var(--primary) 0%, transparent);
  }
}
.marker-svg {
  width: 14px;
  height: 14px;
}
@keyframes marker-pulse {
  0% {
    box-shadow: 0 0 0 0 color-mix(in srgb, var(--danger) 65%, transparent);
  }
  70% {
    box-shadow: 0 0 0 12px color-mix(in srgb, var(--danger) 0%, transparent);
  }
  100% {
    box-shadow: 0 0 0 0 color-mix(in srgb, var(--danger) 0%, transparent);
  }
}
.point-grid-wrap {
  min-width: 0;
}
.point-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: 10px;
  margin-top: 10px;
}
.point-card {
  text-align: left;
  padding: 12px 14px;
  border-radius: var(--radius-md);
  border: 1px solid var(--border-strong);
  border-left: 3px solid var(--border-hover);
  background: var(--surface-inset);
  color: var(--text);
  cursor: pointer;
  transition:
    border-color 0.15s ease,
    box-shadow 0.15s ease;
}
.point-card:hover {
  border-color: var(--primary-border);
}
.point-card.marker-alarm {
  border-color: var(--danger-border);
  border-left-color: var(--danger);
  background: var(--surface-inset);
  animation: none;
}
.point-card.marker-online {
  border-left-color: var(--success);
}
.point-card.marker-offline {
  border-left-color: var(--offline);
}
.point-card.selected {
  border-color: var(--primary);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--primary) 26%, transparent);
}
.point-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.point-card-id {
  display: block;
  margin-top: 4px;
  color: var(--text-muted);
  font-family: var(--font-mono);
  font-size: 12px;
}
.point-card-alarm {
  margin: 6px 0 0;
  font-size: 12px;
  font-weight: 500;
  color: var(--danger-text);
}
.detail-hero {
  padding: 14px;
  background: var(--surface-inset);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
}
.detail-hero__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--space-3);
  padding-bottom: 12px;
  border-bottom: 1px solid var(--border);
}
.detail-hero__title {
  display: grid;
  gap: 2px;
  min-width: 0;
}
.detail-hero__title strong {
  color: var(--text-strong);
  font-size: var(--font-size-md);
  line-height: 1.4;
}
.detail-hero__title small {
  color: var(--text-muted);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
}
.detail-kv {
  display: grid;
  gap: 8px;
  margin: 12px 0 0;
}
.detail-kv > div {
  display: grid;
  grid-template-columns: 72px minmax(0, 1fr);
  gap: 10px;
  align-items: baseline;
  font-size: var(--font-size-sm);
}
.detail-kv dt {
  color: var(--text-muted);
}
.detail-kv dd {
  margin: 0;
  color: var(--text);
  word-break: break-word;
}
.telemetry-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}
.telemetry-item {
  display: grid;
  gap: 4px;
  padding: 10px 12px;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  min-width: 0;
}
.telemetry-item__key {
  color: var(--text-muted);
  font-size: var(--font-size-xs);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.telemetry-item__val {
  color: var(--text-strong);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  font-variant-numeric: tabular-nums;
  word-break: break-all;
}
.detail-block {
  padding: 12px;
  background: var(--surface-inset);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
}
.detail-block--alarm {
  border-color: var(--danger-border);
}
.detail-block-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.alarm-content {
  margin: 6px 0 4px;
  color: var(--text-strong);
}
.detail-actions {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}
.muted-note {
  color: var(--text-secondary);
  font-size: 12px;
  line-height: 1.55;
  overflow-wrap: anywhere;
}
@media (max-width: 1180px) {
  .floor-monitor-page,
  .floor-monitor-page:has(.floor-detail-panel) {
    grid-template-columns: 220px minmax(0, 1fr);
  }
  .floor-detail-panel {
    grid-column: 1 / -1;
    max-height: none;
  }
}
@media (max-width: 820px) {
  .floor-monitor-page,
  .floor-monitor-page:has(.floor-detail-panel) {
    grid-template-columns: 1fr;
  }
}
</style>
