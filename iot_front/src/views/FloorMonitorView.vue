<script setup>
import { takeNavigation } from '../router/paths'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { AlertTriangle, Building2, Layers, MapPin, RefreshCw } from '@lucide/vue'
import { api, apiBlob, formatTime, isAbort, notifyError } from '../api'
import { alarmLevels, alarmStatuses, alarmType, label, tagType } from '../labels'
import { can } from '../permissions'
import { useListLoader } from '../composables/useListLoader'
import { useRealtime } from '../composables/useRealtime'
import { UiMessage } from '../ui/feedback.js'
import StatusDot from '../components/layout/StatusDot.vue'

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
    releasePlan()
    return
  }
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

watch(selectedFloorId, () => {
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
  releasePlan()
})
</script>

<template>
  <div class="floor-monitor-page">
    <aside class="floor-sidebar surface-card" v-loading="treeLoading">
      <div class="sidebar-head">
        <strong>楼层导航</strong>
        <ui-button v-permission="'menu:sites'" size="small" plain type="primary" @click="emit('navigate', 'sites')">点位维护</ui-button>
      </div>
      <div v-if="!floorTree.length && !treeLoading" class="sidebar-empty">
        <p>尚未维护单位、建筑和楼层。</p>
        <ui-button v-permission="'menu:sites'" size="small" type="primary" @click="emit('navigate', 'sites')">前往单位建筑配置</ui-button>
      </div>
      <div v-else class="tree-scroll">
        <div v-for="u in floorTree" :key="u.id" class="tree-unit">
          <div class="tree-unit-title"><Building2 class="tree-icon" />{{ u.name }}</div>
          <div v-for="b in u.buildings" :key="b.id" class="tree-building">
            <div class="tree-building-title"><Layers class="tree-icon" />{{ b.name }}</div>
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
          </div>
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
            <span class="chip">共 {{ monitor.summary.total }} 点位</span>
            <span class="chip chip-alarm">告警 {{ monitor.summary.alarm }}</span>
            <span class="chip chip-online">在线 {{ monitor.summary.online }}</span>
            <span class="chip chip-offline">离线 {{ monitor.summary.offline }}</span>
            <span v-if="monitor.summary.unknown" class="chip chip-unknown">未知 {{ monitor.summary.unknown }}</span>
          </div>
        </div>
        <div class="stage-controls">
          <ui-radio-group v-model="statusFilter" size="small" class="segmented-choice-group">
            <ui-radio-button value="ALL">全部</ui-radio-button>
            <ui-radio-button value="ALARM">告警</ui-radio-button>
            <ui-radio-button value="OFFLINE">离线</ui-radio-button>
            <ui-radio-button value="ONLINE">在线</ui-radio-button>
            <ui-radio-button value="UNKNOWN">未知</ui-radio-button>
          </ui-radio-group>
          <template v-if="planUrl">
            <ui-button size="small" :disabled="zoom <= 1" @click="adjustZoom(-0.5)">缩小</ui-button>
            <ui-button size="small" :disabled="zoom === 1" title="重置为 100%" @click="resetZoom">{{ Math.round(zoom * 100) }}%</ui-button>
            <ui-button size="small" :disabled="zoom >= 4" @click="adjustZoom(0.5)">放大</ui-button>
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
          <ui-button size="small" plain type="primary" @click="openPoint(selectedPoint)">查看详情</ui-button>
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
        @wheel.prevent="onPlanWheel"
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
            <small>{{ pt.deviceId }}</small>
            <p v-if="pt.topAlarm" class="point-card-alarm">
              {{ alarmType(pt.topAlarm.alarmType) }} · {{ label(alarmLevels, pt.topAlarm.alarmLevel) }}
            </p>
          </button>
        </div>
      </div>
    </section>

    <ui-drawer
      v-model="drawerVisible"
      :title="selectedPoint ? selectedPoint.name || selectedPoint.deviceName || selectedPoint.deviceId : '点位详情'"
      size="min(460px, 94vw)"
      :show-mask="false"
      :block-scroll="false"
      :trap-focus="false"
    >
      <template v-if="selectedPoint">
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

        <div v-if="selectedPoint.topAlarm" class="detail-block top-gap">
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

        <div class="drawer-footer-actions top-gap">
          <ui-button @click="drawerVisible = false">关闭</ui-button>
          <ui-button type="primary" @click="emit('navigate', 'devices', { deviceId: selectedPoint.deviceId })">查看设备详情</ui-button>
        </div>
      </template>
    </ui-drawer>
  </div>
</template>

<style scoped>
.floor-monitor-page {
  display: grid;
  grid-template-columns: 260px minmax(0, 1fr);
  gap: 14px;
  align-items: start;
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
}
.tree-scroll {
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.tree-unit-title,
.tree-building-title {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-weight: 600;
  color: var(--text-strong);
}
.tree-building {
  margin-left: 10px;
  margin-top: 6px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.tree-building-title {
  font-weight: 500;
  color: var(--text-muted);
}
.tree-icon {
  width: 14px;
  height: 14px;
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
}
.summary-chips {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}
.chip {
  font-size: 12px;
  padding: 2px 8px;
  border-radius: 999px;
  background: var(--surface-sunken);
  color: var(--text-secondary);
}
.chip-alarm {
  background: var(--danger-soft);
  color: var(--danger-text);
  font-weight: 600;
}
.chip-online {
  background: var(--success-soft);
  color: var(--success-text);
}
.chip-offline {
  color: var(--text-muted);
}
.chip-unknown {
  background: var(--warning-soft);
  color: var(--warning-text);
}
.drawer-footer-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
  padding-top: var(--space-3);
  border-top: 1px solid var(--border);
}
.stage-controls {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.plan-canvas-wrap {
  max-height: 65vh;
  cursor: grab;
  overflow: auto;
  border: 1px solid var(--border);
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
  border: 2px solid var(--text-inverse);
  color: var(--text-inverse);
  font-size: 12px;
  cursor: pointer;
  box-shadow: var(--shadow-sm);
  white-space: nowrap;
}
.marker-online {
  background: var(--success);
}
.marker-offline {
  background: var(--text-muted);
}
.marker-alarm {
  background: var(--danger);
  animation: marker-pulse 1.5s infinite;
}
.plan-marker.selected {
  transform: translate(-50%, -50%) scale(1.16);
  border-color: var(--warning);
  outline: 3px solid var(--primary);
  outline-offset: 2px;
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
}
.located-banner__actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex: none;
}
@keyframes marker-selected-pulse {
  0% {
    box-shadow: 0 0 0 0 color-mix(in srgb, var(--primary) 70%, transparent);
  }
  70% {
    box-shadow: 0 0 0 16px color-mix(in srgb, var(--primary) 0%, transparent);
  }
  100% {
    box-shadow: 0 0 0 0 color-mix(in srgb, var(--primary) 0%, transparent);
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
.point-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: 10px;
  margin-top: 10px;
}
.point-card {
  text-align: left;
  padding: 12px;
  border-radius: var(--radius-md);
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--text);
  cursor: pointer;
}
.point-card.marker-alarm {
  border-color: var(--danger-border);
  background: var(--danger-soft);
  animation: none;
}
.point-card.marker-online {
  background: var(--surface);
}
.point-card.marker-offline {
  background: var(--surface);
}
.point-card.selected {
  border-color: var(--primary);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--primary) 30%, transparent);
}
.point-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.point-card-alarm {
  margin: 6px 0 0;
  font-size: 12px;
  color: var(--danger-text);
}
.detail-hero {
  padding: 14px;
  background: var(--surface-muted);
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
  background: var(--surface-muted);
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
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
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
  color: var(--text-muted);
  font-size: 12px;
}
@media (max-width: 900px) {
  .floor-monitor-page {
    grid-template-columns: 1fr;
  }
}
</style>
