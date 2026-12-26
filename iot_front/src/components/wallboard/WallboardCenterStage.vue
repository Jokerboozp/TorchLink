<script setup>
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import {
  ArrowUpRight,
  ChevronDown,
  Eye,
  Grid2x2,
  Layers,
  List,
  MapPinned,
  Minus,
  Plus,
  RotateCw,
  Scan,
  Square,
  TriangleAlert,
  Video,
  X
} from '@lucide/vue'
import { api, apiBlob, formatTime, isAbort } from '../../api'
import { useListLoader } from '../../composables/useListLoader'
import { alarmType } from '../../labels'
import { can } from '../../permissions'

const AlarmLinkedCameras = defineAsyncComponent(() => import('../AlarmLinkedCameras.vue'))
const CameraPlayer = defineAsyncComponent(() => import('../CameraPlayer.vue'))

const props = defineProps({
  floors: { type: Array, required: true },
  focus: Object,
  revision: Number,
  cycle: Boolean,
  allowVideo: Boolean,
  canListCameras: Boolean,
  cameras: Object
})
const video = defineModel('video', { type: Boolean })
const blueprint = defineModel('blueprint', { type: Boolean })
const emit = defineEmits(['select', 'navigate'])
const floorId = ref('')
const floor = computed(() => props.floors.find(f => f.id === floorId.value))
const monitor = ref(null)
const monitorError = ref(false)
const monitorLoader = useListLoader()
const planLoader = useListLoader()
const plan = ref('')
const planError = ref(false)
const ratio = ref(1)
const zoom = ref(1)
const listMode = ref(false)
const pointId = ref('')
const cameraId = ref('')
const points = computed(() => monitor.value?.points || [])
const selected = computed(() => points.value.find(p => p.id === pointId.value))
const hasPosition = p => p.x != null && p.y != null
const markers = computed(() => points.value.filter(hasPosition))
const pointList = computed(() => [...points.value].sort((a, b) => Number(!!b.topAlarm) - Number(!!a.topAlarm)))
const legend = { ALARM: '告警', ONLINE: '在线', OFFLINE: '离线', UNKNOWN: '未知' }
const pointName = p => p.name || p.deviceName || p.deviceId
const position = p => ({ left: `${p.x * 100}%`, top: `${p.y * 100}%` })
const focusedPoint = computed(() => {
  const a = props.focus
  if (!a || a.location?.floorId !== floorId.value) return null
  if (a.location.pointId) return points.value.find(p => p.id === a.location.pointId)
  return points.value.find(p => p.topAlarm?.alarmId === a.alarmId)
})
const showPlan = computed(() => plan.value && !listMode.value)
let planKey = ''
let drag = null

function releasePlan() {
  planLoader.cancel()
  if (plan.value) URL.revokeObjectURL(plan.value)
  plan.value = ''
  planKey = ''
}

async function loadMonitor() {
  const id = floorId.value
  if (!id) return
  const path = `/api/v1/sites/floors/${encodeURIComponent(id)}`
  try {
    monitor.value = await monitorLoader.run(signal => api(path + '/monitor', { signal }))
    monitorError.value = false
  } catch (err) {
    if (!isAbort(err)) monitorError.value = true
    return
  }
  const meta = monitor.value.floor
  const key = `${id}:${meta.version}`
  if (meta.hasPlan && key === planKey) return
  releasePlan()
  planError.value = false
  if (!meta.hasPlan) return
  planKey = key
  ratio.value = floor.value?.plan?.width / floor.value?.plan?.height || 1
  try {
    const blob = await planLoader.run(signal => apiBlob(path + '/plan', { signal }))
    plan.value = URL.createObjectURL(blob)
  } catch (err) {
    if (!isAbort(err)) onImageError()
  }
}

function onImageError() {
  releasePlan()
  planError.value = true
}

function locate(alarm) {
  const target = props.floors.find(f => f.id === alarm?.location?.floorId)
  if (!target) return
  floorId.value = target.id
  pointId.value = ''
  zoom.value = 1
  listMode.value = false
}
defineExpose({ locate })

watch(
  () => props.floors,
  floors => {
    if (!floor.value) {
      const target = floors.find(f => f.id === props.focus?.location?.floorId) || floors.find(f => f.plan) || floors[0]
      floorId.value = target?.id || ''
    }
  },
  { immediate: true }
)
watch(
  () => props.focus?.alarmId,
  () => locate(props.focus)
)
watch(
  [floorId, () => props.revision],
  ([id], [previous]) => {
    if (id !== previous) {
      monitorLoader.cancel()
      releasePlan()
      monitor.value = null
      monitorError.value = false
      planError.value = false
      zoom.value = 1
      pointId.value = ''
      listMode.value = false
    }
    if (!monitorLoader.loading.value) void loadMonitor()
  },
  { immediate: true }
)
watch(
  () => props.cycle && !video.value && !selected.value && !cameraId.value && props.floors.length > 1,
  (enabled, _, cleanup) => {
    if (!enabled) return
    const timer = window.setInterval(() => {
      const plans = props.floors.filter(f => f.plan)
      const pool = plans.length > 1 ? plans : props.floors
      if (pool.length) floorId.value = pool[(pool.indexOf(floor.value) + 1) % pool.length].id
    }, 15000)
    cleanup(() => window.clearInterval(timer))
  },
  { immediate: true }
)
onBeforeUnmount(releasePlan)

function toggleList() {
  listMode.value = !listMode.value
  pointId.value = ''
}

function zoomBy(delta) {
  zoom.value = Math.min(4, Math.max(1, zoom.value + delta))
}
function onWheel(event) {
  if (!event.ctrlKey && !event.metaKey) return
  event.preventDefault()
  zoomBy(event.deltaY > 0 ? -0.25 : 0.25)
}
function startDrag(event) {
  if (zoom.value === 1 || event.button !== 0 || event.pointerType === 'touch' || event.target.closest('button')) return
  const box = event.currentTarget
  box.setPointerCapture(event.pointerId)
  drag = { x: event.clientX + box.scrollLeft, y: event.clientY + box.scrollTop }
}
function moveDrag(event) {
  if (drag && event.currentTarget.hasPointerCapture(event.pointerId)) {
    event.currentTarget.scrollTo(drag.x - event.clientX, drag.y - event.clientY)
  }
}
async function inspectPoint(point) {
  if (point.topAlarm?.alarmId) {
    emit('select', point.topAlarm.alarmId)
    await nextTick()
  }
  pointId.value = point.id
}

const channels = computed(() => (props.cameras?.items || []).filter(c => c.enabled !== false))
const floorCameras = computed(() => channels.value.filter(c => c.floorId === floorId.value && hasPosition(c)))
const camera = computed(() => channels.value.find(c => c.id === cameraId.value))
const popup = ref(null)
async function openCamera(cam) {
  cameraId.value = cam.id
  await nextTick()
  popup.value?.showModal()
}

const wallMode = ref(false)
const wallSize = ref(4)
const wallIds = ref([])
const wallCameras = computed(() => wallIds.value.map(id => channels.value.find(c => c.id === id)).filter(Boolean))
watch(
  channels,
  list => {
    const kept = wallIds.value.filter(id => list.some(c => c.id === id))
    wallIds.value = kept.length ? kept : list.slice(0, wallSize.value).map(c => c.id)
  },
  { immediate: true }
)
watch(video, () => {
  wallMode.value = false
})
watch(wallSize, size => {
  const ids = new Set([...wallIds.value, ...channels.value.map(c => c.id)])
  wallIds.value = [...ids].slice(0, size)
})
function toggleCamera(id) {
  wallIds.value = wallIds.value.includes(id) ? wallIds.value.filter(i => i !== id) : [...wallIds.value, id].slice(-wallSize.value)
}
</script>

<template>
  <section class="wb-panel wb-main stage">
    <header class="wb-heading">
      <label v-if="!video" class="floor" :title="floor?.path">
        <Layers /><strong>{{ floor?.path }}</strong
        ><ChevronDown />
        <select v-model="floorId" aria-label="切换监测楼层">
          <option v-for="f in floors" :key="f.id" :value="f.id">
            {{ f.path }}{{ monitor?.floorCounts?.[f.id] ? ` · ${monitor.floorCounts[f.id]} 条告警` : '' }}
          </option>
        </select>
      </label>
      <h2 v-else><Video />现场视频</h2>
      <div v-if="allowVideo" class="wb-switch">
        <button :class="{ active: !video }" @click="video = false"><MapPinned />{{ floors.length ? '楼层监控' : '返回概览' }}</button>
        <button :class="{ active: video }" @click="video = true"><Video />视频监控</button>
      </div>
      <button v-else-if="can('menu:floorplan')" class="wb-icon" title="打开平面监控" @click="emit('navigate', 'floorplan', { floorId })">
        <ArrowUpRight />
      </button>
    </header>
    <template v-if="!video">
      <div v-if="monitorError" class="warning">楼层状态同步失败 <button @click="loadMonitor">重试</button></div>
      <div class="scene">
        <div v-if="!monitor || (!plan && planLoader.loading.value)" class="wb-empty">
          {{ monitorError ? '楼层信息不可用' : '正在加载楼层…' }}
        </div>
        <div
          v-else-if="showPlan"
          class="viewport"
          :class="{ zoomed: zoom > 1 }"
          @pointerdown="startDrag"
          @pointermove="moveDrag"
          @lostpointercapture="drag = null"
          @wheel="onWheel"
          @click.self="pointId = ''"
        >
          <div class="drawing" :style="{ '--ratio': ratio, '--zoom': zoom }">
            <img
              :src="plan"
              alt="楼层平面图"
              :class="{ blueprint }"
              draggable="false"
              @load="ratio = $event.target.naturalWidth / $event.target.naturalHeight"
              @error="onImageError"
              @click="pointId = ''"
            />
            <button
              v-for="p in markers"
              :key="p.id"
              class="marker"
              :class="[p.businessStatus, { focused: p.id === focusedPoint?.id, picked: p.id === pointId }]"
              :style="position(p)"
              :title="`${pointName(p)} · ${legend[p.businessStatus]}`"
              @click="inspectPoint(p)"
            >
              <TriangleAlert v-if="p.businessStatus === 'ALARM'" />
              <span v-if="p.id === focusedPoint?.id" class="tag" :class="{ below: p.y < 0.18, left: p.x < 0.18, right: p.x > 0.82 }">{{
                pointName(p)
              }}</span>
            </button>
            <button
              v-for="c in floorCameras"
              :key="c.id"
              class="marker camera"
              :style="position(c)"
              :title="`查看视频 · ${c.name}`"
              @click="openCamera(c)"
            >
              <Video />
            </button>
          </div>
        </div>
        <div v-else class="point-list">
          <p v-if="!plan">{{ planError ? '平面图加载失败' : '该楼层未上传平面图' }}，以下为楼层点位</p>
          <div v-if="pointList.length" class="tiles">
            <button v-for="p in pointList" :key="p.id" :class="p.businessStatus" @click="inspectPoint(p)">
              <strong>{{ pointName(p) }}</strong>
              <span><i />{{ legend[p.businessStatus] }}</span>
              <small>{{ p.deviceName || p.deviceId }}</small>
            </button>
          </div>
          <div v-else class="wb-empty">当前楼层暂无点位</div>
        </div>

        <aside v-if="selected" @keydown.esc="pointId = ''">
          <div class="point-heading">
            <strong>{{ pointName(selected) }}</strong
            ><span :class="selected.businessStatus">{{ legend[selected.businessStatus] }}</span>
            <button class="wb-icon" aria-label="关闭点位信息" @click="pointId = ''"><X /></button>
          </div>
          <p>{{ selected.deviceName || selected.deviceId }} · 最近上报 {{ formatTime(selected.lastSeenAt) }}</p>
          <p v-if="selected.topAlarm" class="ALARM">{{ alarmType(selected.topAlarm.alarmType) }} · {{ selected.topAlarm.content }}</p>
          <button v-if="can('menu:floorplan')" class="link" @click="emit('navigate', 'floorplan', { floorId, pointId })">
            平面监控 <ArrowUpRight />
          </button>
          <button v-if="can('menu:devices')" class="link" @click="emit('navigate', 'devices', { deviceId: selected.deviceId })">
            设备详情 <ArrowUpRight />
          </button>
          <button
            v-if="can('menu:alarms') && selected.topAlarm"
            class="link"
            @click="emit('navigate', 'alarms', { alarmId: selected.topAlarm.alarmId })"
          >
            处置告警 <ArrowUpRight />
          </button>
        </aside>
      </div>

      <footer>
        <div v-if="monitor" class="legend">
          <template v-for="(text, key) in legend" :key="key">
            <span v-if="key !== 'UNKNOWN' || monitor.summary?.unknown" :class="key"
              ><i />{{ text }} <b>{{ monitor.summary?.[key.toLowerCase()] ?? '—' }}</b></span
            >
          </template>
          <span v-if="cycle && floors.length > 1" title="每 15 秒轮巡楼层"><RotateCw />轮巡</span>
        </div>
        <div v-if="plan" class="tools">
          <button class="wb-icon" :title="listMode ? '查看平面图' : '查看全部点位'" @click="toggleList">
            <MapPinned v-if="listMode" /><List v-else />
          </button>
          <template v-if="showPlan">
            <button
              class="wb-icon"
              :class="{ active: blueprint }"
              :title="blueprint ? '查看原图' : '切换蓝图'"
              @click="blueprint = !blueprint"
            >
              <Eye />
            </button>
            <button class="wb-icon" title="缩小" :disabled="zoom <= 1" @click="zoomBy(-0.5)"><Minus /></button>
            <button class="reset" title="重置缩放" @click="zoom = 1">{{ Math.round(zoom * 100) }}%</button>
            <button class="wb-icon" title="放大" :disabled="zoom >= 4" @click="zoomBy(0.5)"><Plus /></button>
            <button
              v-if="allowVideo && can('menu:floorplan')"
              class="wb-icon"
              title="进入平面监控"
              @click="emit('navigate', 'floorplan', { floorId })"
            >
              <Scan />
            </button>
          </template>
        </div>
      </footer>
    </template>

    <template v-else>
      <div v-if="canListCameras && focus" class="video-tabs">
        <button :class="{ active: !wallMode }" @click="wallMode = false">告警联动</button>
        <button :class="{ active: wallMode }" @click="wallMode = true">视频墙</button>
      </div>
      <div v-if="focus && (!canListCameras || !wallMode)" class="linked">
        <AlarmLinkedCameras :key="focus.alarmId" :alarm="focus" />
      </div>
      <div v-else-if="!channels.length || !cameras?.mediaConfigured" class="wb-empty">
        {{ !cameras ? '摄像头列表不可用' : !channels.length ? '暂无已启用的摄像头' : '流媒体服务未配置' }}
        <button v-if="can('menu:cameras')" class="wb-btn" @click="emit('navigate', 'cameras')">打开视频监控</button>
      </div>
      <template v-else>
        <div class="video-tabs">
          <button class="wb-icon" :class="{ active: wallSize === 1 }" title="单画面" @click="wallSize = 1"><Square /></button>
          <button class="wb-icon" :class="{ active: wallSize === 4 }" title="四宫格" @click="wallSize = 4"><Grid2x2 /></button>
          <div class="strip">
            <button v-for="cam in channels" :key="cam.id" :class="{ active: wallIds.includes(cam.id) }" @click="toggleCamera(cam.id)">
              {{ cam.name }}
            </button>
          </div>
        </div>
        <div v-if="!wallCameras.length" class="wb-empty">选择摄像头查看画面</div>
        <div v-else class="wall" :class="{ quad: wallSize === 4 }">
          <CameraPlayer
            v-for="cam in wallCameras"
            :key="cam.id"
            :camera-id="cam.id"
            :camera-name="cam.name"
            :access-type="cam.accessType"
            :has-sub-stream="cam.hasSubStreamUrl"
            :initial-profile="wallSize > 1 && cam.hasSubStreamUrl ? 'sub' : 'main'"
            :compact="wallSize > 1"
          />
        </div>
      </template>
    </template>
    <dialog v-if="camera" ref="popup" @close="cameraId = ''">
      <header class="point-heading">
        <strong>{{ camera.name }}</strong
        ><button class="wb-icon" aria-label="关闭视频" @click="popup.close()"><X /></button>
      </header>
      <CameraPlayer
        v-if="cameras.mediaConfigured"
        :camera-id="camera.id"
        :camera-name="camera.name"
        :access-type="camera.accessType"
        :has-sub-stream="camera.hasSubStreamUrl"
      />
      <div v-else class="wb-empty">流媒体服务未配置</div>
    </dialog>
  </section>
</template>

<style scoped>
.stage {
  container-type: inline-size;
}
.wb-heading {
  padding-block: 1em;
  gap: 1em;
}
.floor,
.point-heading,
footer,
.legend,
.legend span,
.tools,
.tiles span,
.link,
.video-tabs,
.strip {
  display: flex;
  align-items: center;
}
.floor {
  position: relative;
  min-width: 0;
  color: var(--ink);
  gap: 0.62em;
  font-size: 1.15em;
}
.floor strong {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  font-weight: 600;
}
.floor .lucide:first-child {
  color: var(--mint);
}
.floor .lucide:nth-child(3) {
  width: 1em;
  color: var(--muted);
}
.floor select {
  position: absolute;
  opacity: 0;
  width: 100%;
  inset: 0;
  cursor: pointer;
  background: #132234;
  font-size: 0.95em;
}
.floor:focus-within {
  outline: 1px solid var(--blue);
}
.wb-switch {
  flex: none;
}
.scene {
  position: relative;
  isolation: isolate;
  display: flex;
  flex: 1;
  min-height: 0;
  border-block: 1px solid var(--line);
  background-color: #0c1725;
  background-image: radial-gradient(#657e9a35 0.8px, transparent 1px), radial-gradient(ellipse at center, #162b42 0%, transparent 84%);
  background-size:
    18px 18px,
    100% 100%;
}
.viewport {
  flex: 1;
  display: flex;
  container-type: size;
  min-width: 0;
  overflow: auto;
  padding: 1.4em 2em;
  user-select: none;
}
.zoomed {
  cursor: grab;
}
.zoomed:active {
  cursor: grabbing;
}
.drawing {
  flex: none;
  position: relative;
  margin: auto;
  width: calc(min(100cqw, 100cqh * var(--ratio)) * var(--zoom));
  aspect-ratio: var(--ratio);
}
.drawing img {
  display: block;
  width: 100%;
  height: 100%;
  pointer-events: auto;
}
.blueprint {
  filter: grayscale(1) invert(1) sepia(0.48) hue-rotate(165deg) saturate(1.9) brightness(1.25);
  mix-blend-mode: screen;
}
.ONLINE {
  --status: var(--mint);
}
.OFFLINE {
  --status: var(--offline);
}
.UNKNOWN {
  --status: var(--amber);
}
.ALARM {
  --status: var(--red);
}
.marker {
  position: absolute;
  transform: translate(-50%, -50%);
  display: grid;
  place-items: center;
  width: 0.95em;
  height: 0.95em;
  color: #efffff;
  border-radius: 50%;
  background: var(--status);
  border: 2px solid #102638;
  box-shadow:
    0 0 0 4px color-mix(in srgb, var(--status) 17%, transparent),
    0 2px 6px #061320aa;
}
.marker::before {
  content: '';
  position: absolute;
  inset: -0.45em;
  border-radius: 50%;
}
.marker.ALARM {
  background: #f3545f;
  width: 1.82em;
  height: 1.82em;
  border-color: #ffb4b4;
  z-index: 2;
}
.marker.ALARM .lucide {
  width: 1.04em;
  height: 1.04em;
  stroke-width: 2.5;
}
.marker.focused.ALARM {
  box-shadow:
    0 0 0 0.45em #ff545e50,
    0 0 0 0.92em #ff545e22,
    0 3px 24px #fa35477a;
  z-index: 3;
}
.marker.camera {
  background: #186fb1;
  border: 1px solid #8cceff;
  width: 1.66em;
  height: 1.66em;
  border-radius: 6px;
  box-shadow: 0 2px 8px #071424aa;
}
.marker.camera .lucide {
  width: 1em;
  height: 1em;
}
.marker:hover,
.marker.picked {
  outline: 2px solid white;
  outline-offset: 3px;
  z-index: 4;
}
.tag {
  position: absolute;
  width: max-content;
  bottom: calc(100% + 1em);
  padding: 0.32em 0.78em;
  max-width: 14em;
  border-radius: 7px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  background: #112030;
  color: var(--ink);
  border: 1px solid var(--status);
  box-shadow: 0 4px 12px #02081466;
  font-size: 0.9em;
  font-weight: 600;
}
.tag.below {
  bottom: auto;
  top: calc(100% + 1em);
}
.tag.left {
  left: -0.4em;
}
.tag.right {
  right: -0.4em;
}
footer {
  flex: none;
  min-height: 3.65em;
  flex-wrap: wrap;
  gap: 0.45em;
  justify-content: space-between;
  padding: 0.5em 1.1em 0.5em 1.55em;
}
.legend {
  gap: 1.45em;
  font-size: 0.92em;
  color: var(--muted);
}
.legend span,
.tiles span {
  gap: 0.56em;
}
.legend i,
.tiles i {
  background: var(--status);
  width: 0.65em;
  height: 0.65em;
  border-radius: 50%;
}
.legend b {
  color: var(--ink);
  font-size: 1.08em;
  font-weight: 600;
}
.legend .ALARM b {
  color: var(--red);
}
.tools {
  gap: 0.2em;
  margin-left: auto;
}
.tools .wb-icon {
  width: 2.22em;
  height: 2.22em;
}
.tools .reset {
  min-width: 3.25em;
  color: #d2e2f3;
  font-size: 0.93em;
}
.tools .active,
.video-tabs .active,
.link {
  color: var(--mint);
}
.warning,
.point-list p {
  color: var(--amber);
  padding: 0.6em 1.5em;
  margin: 0;
  font-size: 0.94em;
}
.warning button {
  margin-left: 0.6em;
  text-decoration: underline;
}
.point-list {
  overflow: auto;
  flex: 1;
  min-width: 0;
  min-height: 0;
  padding: 1em;
}
.linked {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  padding: 0 1em 1em;
}
.linked :deep(.alarm-cameras) {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-bottom: 0;
  overflow: hidden;
}
.linked :deep(.alarm-cameras__head),
.linked :deep(.alarm-cameras__meta),
.linked :deep(.alarm-cameras__notice) {
  flex: none;
}
.linked :deep(.camera-player) {
  flex: 1;
  min-height: 0;
}
.linked :deep(.camera-player__stage) {
  flex: 1;
  min-height: 0;
  aspect-ratio: auto;
}
.point-list p {
  color: var(--muted);
  padding: 0 0 1em;
}
.tiles {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 14em), 1fr));
  gap: 0.8em;
}
.tiles button {
  background: #172638;
  border: 1px solid #31465e;
  padding: 1em;
  text-align: left;
  border-radius: 11px;
  display: grid;
  grid-template-columns: 1fr auto;
  gap: 0.35em;
  overflow-wrap: anywhere;
}
.tiles button:hover,
.tiles button.ALARM {
  border-color: var(--status);
}
.tiles span {
  font-size: 0.9em;
  color: var(--status);
}
.tiles small {
  color: var(--muted);
  grid-column: 1/-1;
}
aside,
dialog {
  background: #172638;
  color: var(--ink);
  padding: 0.85em 1.25em 1.1em;
  border: 1px solid #40556e;
  box-shadow: 0 12px 36px #03091380;
  border-radius: 12px;
}
aside {
  position: absolute;
  left: 1em;
  bottom: 1em;
  max-width: min(27em, 100% - 2em);
  max-height: calc(100% - 2em);
  overflow: auto;
  overflow-wrap: anywhere;
  z-index: 5;
}
.point-heading {
  gap: 0.7em;
}
.point-heading span,
aside p.ALARM {
  color: var(--status);
}
.point-heading button {
  margin-left: auto;
}
aside p {
  margin: 0.5em 0;
  color: #b9cbdf;
  font-size: 0.92em;
}
.link {
  display: inline-flex;
  font-size: 0.92em;
  gap: 0.3em;
  margin: 0.5em 1em 0 0;
}
dialog {
  margin: auto;
  width: min(920px, 92vw, calc((88dvh - 7.5em) * 16 / 9 + 2.5em));
  max-height: 88dvh;
  overflow: hidden;
}
dialog[open] {
  display: flex;
  flex-direction: column;
  gap: 0.65em;
}
dialog .point-heading {
  flex: none;
}
dialog :deep(.camera-player) {
  flex: 1;
  min-height: 0;
}
dialog :deep(.camera-player__stage) {
  flex: 1;
  min-height: 0;
  aspect-ratio: 16 / 9;
  max-height: calc(88dvh - 7.5em);
}
dialog::backdrop {
  background: #020912bb;
}
.video-tabs,
.strip {
  flex: none;
  padding: 0.35em 1.5em 0.7em;
  gap: 1em;
  color: var(--muted);
}
.strip {
  flex: 1;
  overflow: auto;
  white-space: nowrap;
  padding: 0;
  min-width: 0;
}
.wall {
  flex: 1;
  min-height: 0;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  grid-template-rows: minmax(0, 1fr);
  overflow: hidden;
  gap: 0.65em;
  padding: 0 1em 1em;
}
.wall.quad {
  grid-template-columns: repeat(2, minmax(0, 1fr));
  grid-template-rows: repeat(2, minmax(0, 1fr));
}
.wall :deep(.camera-player) {
  height: 100%;
  min-height: 0;
}
.wall :deep(.camera-player__stage) {
  min-height: 0;
  flex: 1;
  aspect-ratio: auto;
}
@container (max-width:630px) {
  .wb-heading {
    flex-wrap: wrap;
    gap: 0.6em;
    padding: 0.8em 1em;
  }
  .floor {
    font-size: 1.05em;
  }
  .viewport {
    padding: 0.85em;
  }
  footer {
    padding: 0.6em 1em;
    gap: 0.45em;
  }
  .legend {
    gap: 0.95em;
  }
  .tools {
    gap: 0;
  }
  .wall.quad {
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: none;
    grid-auto-rows: minmax(220px, 1fr);
    overflow: auto;
  }
  .marker {
    font-size: 0.8em;
  }
}
</style>
