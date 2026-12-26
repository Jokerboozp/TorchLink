<script setup>
// 单位建筑：维护单位、建筑、楼层与平面图，在平面图上标注设备或部件位置。
// 告警生成时记录位置快照；按单位授权的用户可见该单位下已标注的设备。
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, toRef, watch } from 'vue'
import { ChevronDown, ChevronRight, Download, MapPin, Monitor, Plus, RefreshCw, Upload, Video } from '@lucide/vue'
import { api, apiBlob, download, isAbort, notifyError } from '../api'
import { useListLoader } from '../composables/useListLoader'
import { useDeviceSearch } from '../composables/useDeviceSearch'
import { confirmDelete } from '../deleteAction'
import { UiMessage } from '../ui/feedback.js'
import { errorMessage } from '../presentation'
import { can, permissionState } from '../permissions'
import FilterBar from '../components/layout/FilterBar.vue'
import DataTableCard from '../components/layout/DataTableCard.vue'
import { clientPagination } from '../listPagination'
import { usePageState } from '../composables/usePageState.js'
import { confirmClose, trackDialogForm } from '../composables/unsavedGuard.js'
import RowActions from '../components/layout/RowActions.vue'
import SiteEditorDialog from '../components/sites/SiteEditorDialog.vue'
import SiteImportDialog from '../components/sites/SiteImportDialog.vue'
import { floorLabel, pointFraction, sitePayload, siteTree } from '../sites'
const emit = defineEmits(['navigate'])

const data = reactive({ units: [], buildings: [], floors: [], points: [] })
const loading = ref(false),
  loadError = ref('')
const selected = reactive({ kind: '', id: '' })
const kinds = {
  unit: { path: 'units', label: '单位' },
  building: { path: 'buildings', label: '建筑' },
  floor: { path: 'floors', label: '楼层' },
  point: { path: 'points', label: '设备点位' }
}
const tree = computed(() => siteTree(data))
const expandedUnits = ref(new Set())
const expandedBuildings = ref(new Set())
const hasExpanded = computed(() => expandedUnits.value.size > 0 || expandedBuildings.value.size > 0)
function isUnitOpen(id) {
  return expandedUnits.value.has(id)
}
function isBuildingOpen(id) {
  return expandedBuildings.value.has(id)
}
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
function collapseAllTree() {
  expandedUnits.value = new Set()
  expandedBuildings.value = new Set()
}
function expandPathForSelection() {
  if (selected.kind === 'building') {
    const b = data.buildings.find(item => item.id === selected.id)
    if (b?.unitId) expandedUnits.value = new Set([...expandedUnits.value, b.unitId])
  } else if (selected.kind === 'floor') {
    const f = data.floors.find(item => item.id === selected.id)
    const b = f ? data.buildings.find(item => item.id === f.buildingId) : null
    if (b?.unitId) expandedUnits.value = new Set([...expandedUnits.value, b.unitId])
    if (b?.id) expandedBuildings.value = new Set([...expandedBuildings.value, b.id])
  }
}
const unit = computed(() => data.units.find(item => item.id === (selected.kind === 'unit' ? selected.id : building.value?.unitId)))
const building = computed(() =>
  data.buildings.find(item => item.id === (selected.kind === 'building' ? selected.id : floor.value?.buildingId))
)
const floor = computed(() => (selected.kind === 'floor' ? data.floors.find(item => item.id === selected.id) : null))
const visiblePoints = computed(() =>
  data.points.filter(point =>
    selected.kind === 'unit'
      ? point.unitId === selected.id
      : selected.kind === 'building'
        ? point.buildingId === selected.id
        : point.floorId === selected.id
  )
)
// 资料接口一次返回全部单位、建筑、楼层和点位；左侧树需要全部资料，点位表在前端分页。
// 选中的节点与点位表页码在刷新或切换菜单后恢复。
const pointPage = ref(1),
  pointPageSize = ref(10)
usePageState('sites', { kind: toRef(selected, 'kind'), id: toRef(selected, 'id'), page: pointPage, pageSize: pointPageSize })
const { paged: shownPoints, total: pointTotal } = clientPagination(visiblePoints, pointPage, pointPageSize)
const floorPoints = computed(() => (floor.value ? data.points.filter(point => point.floorId === floor.value.id) : []))
const placedOnPlan = computed(() => floorPoints.value.filter(point => point.x != null && point.y != null))

// 摄像头平面图标注（仅在 cameras 插件启用时加载）
const camerasEnabled = computed(() => permissionState.menuEnabled('cameras'))
const allCameras = ref([])
const floorCameras = computed(() => (floor.value ? allCameras.value.filter(c => c.floorId === floor.value.id) : []))
const placedCamerasOnPlan = computed(() => floorCameras.value.filter(c => c.x != null && c.y != null))
const placingCamera = ref(null)
const pickCameraDialog = ref(false)
const pickCameraId = ref('')
const draggingCamera = reactive({ id: '', x: 0, y: 0 })

async function loadCameras() {
  if (!camerasEnabled.value) {
    allCameras.value = []
    return
  }
  try {
    const res = await api('/api/v1/cameras')
    allCameras.value = res.items || []
  } catch {
    allCameras.value = []
  }
}

function cameraSavePayload(cam, overrides = {}) {
  return {
    id: cam.id,
    name: cam.name,
    code: cam.code || '',
    accessType: cam.accessType,
    gbDeviceId: cam.gbDeviceId || '',
    gbChannelId: cam.gbChannelId || '',
    streamUrl: '',
    subStreamUrl: '',
    vendor: cam.vendor || '',
    siteId: cam.siteId || unit.value?.id || '',
    buildingId: cam.buildingId || building.value?.id || '',
    floorId: cam.floorId || '',
    x: cam.x ?? null,
    y: cam.y ?? null,
    enabled: cam.enabled,
    ...overrides
  }
}

async function saveCameraPosition(cam, floorId, x, y) {
  try {
    await api(`/api/v1/cameras/${encodeURIComponent(cam.id)}`, {
      method: 'PUT',
      body: JSON.stringify(
        cameraSavePayload(cam, {
          siteId: unit.value?.id || cam.siteId || '',
          buildingId: building.value?.id || cam.buildingId || '',
          floorId,
          x,
          y
        })
      )
    })
    UiMessage.success(x != null ? `已标注摄像头“${cam.name}”位置` : `已移除摄像头“${cam.name}”平面坐标`)
    await loadCameras()
  } catch (error) {
    notifyError(error)
    await loadCameras()
  }
}

function startPlaceCamera() {
  if (!floor.value || !planUrl.value) return
  if (!allCameras.value.length) {
    UiMessage.warning('暂无可标注的摄像头，请先在「视频监控」中登记摄像头')
    return
  }
  pickCameraId.value = floorCameras.value.find(c => c.x == null)?.id || allCameras.value[0]?.id || ''
  pickCameraDialog.value = true
}

function confirmPickCamera() {
  const cam = allCameras.value.find(c => c.id === pickCameraId.value)
  if (!cam) return
  pickCameraDialog.value = false
  placing.value = null
  placingCamera.value = cam
  UiMessage.info(`在平面图上点击摄像头“${cam.name}”所在位置`)
}

const loader = useListLoader(loading)
async function load() {
  loadError.value = ''
  try {
    const result = await loader.run(signal => api('/api/v1/sites', { signal }))
    Object.assign(data, {
      units: result.units || [],
      buildings: result.buildings || [],
      floors: result.floors || [],
      points: result.points || []
    })
    if (selected.kind && !data[`${selected.kind}s`]?.some(item => item.id === selected.id)) Object.assign(selected, { kind: '', id: '' })
    if (!selected.kind && data.units.length) Object.assign(selected, { kind: 'unit', id: data.units[0].id })
    expandPathForSelection()
    if (camerasEnabled.value) void loadCameras()
  } catch (error) {
    if (!isAbort(error)) loadError.value = errorMessage(error)
  }
}
function select(kind, id) {
  if (selected.kind !== kind || selected.id !== id) pointPage.value = 1
  Object.assign(selected, { kind, id })
  placing.value = null
  placingCamera.value = null
  if (kind === 'unit') {
    toggleUnit(id)
  } else if (kind === 'building') {
    const b = data.buildings.find(item => item.id === id)
    if (b?.unitId && !expandedUnits.value.has(b.unitId)) expandedUnits.value = new Set([...expandedUnits.value, b.unitId])
    toggleBuilding(id)
  }
}

// 资料编辑
const dialog = reactive({ kind: '', visible: false, saving: false, error: '' })
const form = reactive({})
// 资料编辑弹窗关闭前检查未保存的修改。
const formGuard = trackDialogForm(toRef(dialog, 'visible'), () => form)
async function closeEditor() {
  if (dialog.saving) return
  if (await confirmClose(formGuard.dirty())) dialog.visible = false
}
const blank = kind =>
  ({
    unit: { name: '', code: '', address: '', contact: '', phone: '', notes: '' },
    building: { unitId: unit.value?.id || '', name: '', address: '', aboveFloors: 0, belowFloors: 0, notes: '' },
    floor: { buildingId: building.value?.id || '', name: '', level: 1 },
    point: {
      unitId: unit.value?.id || '',
      buildingId: building.value?.id || '',
      floorId: floor.value?.id || '',
      deviceId: '',
      componentId: '',
      name: ''
    }
  })[kind]
function openEditor(kind, row) {
  for (const key of Object.keys(form)) delete form[key]
  Object.assign(form, blank(kind), row ? JSON.parse(JSON.stringify(row)) : {})
  Object.assign(dialog, { kind, visible: true, error: '' })
  if (kind === 'point') {
    devices.value = form.deviceId ? [{ id: form.deviceId, name: row?.deviceName || form.deviceId }] : []
    searchDevices()
  }
}
const pointBuildings = computed(() => data.buildings.filter(item => item.unitId === form.unitId))
const pointFloors = computed(() => data.floors.filter(item => item.buildingId === form.buildingId))
async function save() {
  if (dialog.saving) return
  const kind = dialog.kind,
    path = `/api/v1/sites/${kinds[kind].path}`
  dialog.saving = true
  dialog.error = ''
  try {
    const body = sitePayload({ ...form })
    if (kind === 'point' && body.floorId !== (data.points.find(item => item.id === body.id)?.floorId ?? body.floorId)) {
      delete body.x
      delete body.y
    }
    const saved = await api(body.id ? `${path}/${encodeURIComponent(body.id)}` : path, {
      method: body.id ? 'PUT' : 'POST',
      body: JSON.stringify(body)
    })
    dialog.visible = false
    UiMessage.success(`${kinds[kind].label}已保存`)
    await load()
    if (!body.id && kind !== 'point') select(kind, saved.id)
    if (kind === 'point' && floor.value && saved.floorId === floor.value.id && planUrl.value && saved.x == null) {
      placing.value = saved
      UiMessage.info('在平面图上点击设备所在位置')
    }
  } catch (error) {
    dialog.error = errorMessage(error)
  } finally {
    dialog.saving = false
  }
}
function remove(kind, row) {
  return confirmDelete({
    label: `${kinds[kind].label} ${row.name || row.deviceName || row.deviceId}`,
    path: `/api/v1/sites/${kinds[kind].path}/${encodeURIComponent(row.id)}?version=${row.version}`,
    blockedHint: '仍有下级资料或资料已被他人修改，请刷新后先删除下级资料。',
    onDeleted: async () => {
      if (selected.kind === kind && selected.id === row.id) Object.assign(selected, { kind: '', id: '' })
      await load()
    }
  })
}

// 设备检索
const deviceSearch = useDeviceSearch(() => form.deviceId)
const { devices, loading: devicesLoading, search: searchDevices, onSearch: onDeviceSearch } = deviceSearch

// 平面图
const planUrl = ref(''),
  planLoading = ref(false),
  planError = ref(''),
  uploading = ref(false),
  planInput = ref(null)
const planLoader = useListLoader(planLoading)
function releasePlan() {
  if (planUrl.value) URL.revokeObjectURL(planUrl.value)
  planUrl.value = ''
}
async function loadPlan() {
  releasePlan()
  planError.value = ''
  if (!floor.value?.plan) return planLoader.cancel()
  try {
    const blob = await planLoader.run(signal => apiBlob(`/api/v1/sites/floors/${encodeURIComponent(floor.value.id)}/plan`, { signal }))
    planUrl.value = URL.createObjectURL(blob)
  } catch (error) {
    if (!isAbort(error)) planError.value = errorMessage(error)
  }
}
watch(() => `${floor.value?.id || ''}:${floor.value?.plan?.sha256 || ''}`, loadPlan)
async function uploadPlan(event) {
  const file = event.target.files?.[0]
  event.target.value = ''
  if (!file || !floor.value) return
  uploading.value = true
  try {
    const body = new FormData()
    body.append('file', file)
    await api(`/api/v1/sites/floors/${encodeURIComponent(floor.value.id)}/plan?version=${floor.value.version}`, { method: 'PUT', body })
    UiMessage.success('平面图已上传')
    await load()
  } catch (error) {
    notifyError(error)
  } finally {
    uploading.value = false
  }
}

// 标注与拖动点位
const placing = ref(null),
  planBox = ref(null),
  dragging = reactive({ id: '', x: 0, y: 0 })
async function savePosition(point, x, y) {
  try {
    await api(`/api/v1/sites/points/${encodeURIComponent(point.id)}`, {
      method: 'PUT',
      body: JSON.stringify(sitePayload({ ...point, x, y }))
    })
    await load()
  } catch (error) {
    notifyError(error)
    await load()
  }
}
function placeAt(event) {
  if (!planBox.value) return
  if (placingCamera.value && floor.value) {
    const { x, y } = pointFraction(event, planBox.value.getBoundingClientRect())
    const cam = placingCamera.value
    placingCamera.value = null
    void saveCameraPosition(cam, floor.value.id, x, y)
    return
  }
  if (!placing.value) return
  const { x, y } = pointFraction(event, planBox.value.getBoundingClientRect())
  const point = placing.value
  placing.value = null
  void savePosition(point, x, y)
}
// 键盘标注：开始标注时平面图获得焦点，方向键移动十字光标（按住 Shift 移动更快），Enter 或空格确定，Esc 取消。
const cursor = reactive({ x: 0.5, y: 0.5 })
watch(
  () => placing.value || placingCamera.value,
  item => {
    if (!item) return
    Object.assign(cursor, { x: item.x ?? 0.5, y: item.y ?? 0.5 })
    void nextTick(() => planBox.value?.focus())
  }
)
function placeByKey(event) {
  if (!placing.value && !placingCamera.value) return
  const step = event.shiftKey ? 0.05 : 0.01
  const moves = { ArrowLeft: [-step, 0], ArrowRight: [step, 0], ArrowUp: [0, -step], ArrowDown: [0, step] }
  const clamp = value => Math.round(Math.min(1, Math.max(0, value)) * 10000) / 10000
  if (moves[event.key]) {
    event.preventDefault()
    cursor.x = clamp(cursor.x + moves[event.key][0])
    cursor.y = clamp(cursor.y + moves[event.key][1])
  } else if (event.key === 'Enter' || event.key === ' ') {
    event.preventDefault()
    if (placingCamera.value && floor.value) {
      const cam = placingCamera.value
      placingCamera.value = null
      void saveCameraPosition(cam, floor.value.id, cursor.x, cursor.y)
      return
    }
    const point = placing.value
    placing.value = null
    void savePosition(point, cursor.x, cursor.y)
  } else if (event.key === 'Escape') {
    event.preventDefault()
    placing.value = null
    placingCamera.value = null
  }
}
let stopDragListeners = null
function beginPlanDrag(event, item, dragState, onCommit) {
  if (!planBox.value) return
  event.preventDefault()
  stopDragListeners?.()
  Object.assign(dragState, { id: item.id, x: item.x, y: item.y })
  const move = e => {
    if (!planBox.value) return
    Object.assign(dragState, pointFraction(e, planBox.value.getBoundingClientRect()))
  }
  const cleanup = () => {
    window.removeEventListener('pointermove', move)
    window.removeEventListener('pointerup', up)
    if (stopDragListeners === cleanup) stopDragListeners = null
  }
  const up = () => {
    cleanup()
    const moved = Math.abs(dragState.x - item.x) > 0.002 || Math.abs(dragState.y - item.y) > 0.002
    const { x, y } = dragState
    dragState.id = ''
    if (moved) onCommit(x, y)
  }
  stopDragListeners = cleanup
  window.addEventListener('pointermove', move)
  window.addEventListener('pointerup', up)
}
function startDrag(event, point) {
  if (!can('PUT /api/v1/sites/points/:id')) return
  beginPlanDrag(event, point, dragging, (x, y) => void savePosition(point, x, y))
}
onBeforeUnmount(() => {
  stopDragListeners?.()
  dragging.id = ''
  draggingCamera.id = ''
})
const markerStyle = point => {
  const x = dragging.id === point.id ? dragging.x : point.x,
    y = dragging.id === point.id ? dragging.y : point.y
  return { left: `${x * 100}%`, top: `${y * 100}%` }
}
function startDragCamera(event, cam) {
  if (!can('PUT /api/v1/cameras/:id') || !floor.value) return
  const floorId = floor.value.id
  beginPlanDrag(event, cam, draggingCamera, (x, y) => void saveCameraPosition(cam, floorId, x, y))
}
const cameraMarkerStyle = cam => {
  const x = draggingCamera.id === cam.id ? draggingCamera.x : cam.x,
    y = draggingCamera.id === cam.id ? draggingCamera.y : cam.y
  return { left: `${x * 100}%`, top: `${y * 100}%` }
}

// 批量导入
const importing = reactive({ visible: false, running: false, file: null, result: null, error: '' })
function openImport() {
  Object.assign(importing, { visible: true, running: false, file: null, result: null, error: '' })
}
async function runImport() {
  if (!importing.file || importing.running) return
  importing.running = true
  importing.error = ''
  importing.result = null
  try {
    const body = new FormData()
    body.append('file', importing.file)
    importing.result = await api('/api/v1/sites/import', { method: 'POST', body })
    UiMessage.success('导入完成')
    await load()
  } catch (error) {
    importing.error = errorMessage(error)
    importing.result = error.details?.result || null
  } finally {
    importing.running = false
  }
}
const downloadTemplate = () => download('/api/v1/sites/import-template', '单位点位导入模板.csv').catch(notifyError)

function pointActions(point) {
  return [
    {
      key: 'place',
      label: '标注位置',
      hidden: !floor.value || point.floorId !== floor.value.id || !planUrl.value,
      permission: 'PUT /api/v1/sites/points/:id',
      onClick: () => {
        placing.value = point
        UiMessage.info('在平面图上点击设备所在位置')
      }
    },
    { key: 'edit', label: '编辑', permission: 'PUT /api/v1/sites/points/:id', onClick: () => openEditor('point', point) },
    { key: 'delete', label: '删除', type: 'danger', permission: 'DELETE /api/v1/sites/points/:id', onClick: () => remove('point', point) }
  ]
}
const locationText = point =>
  [data.buildings.find(item => item.id === point.buildingId)?.name, floorLabel(data.floors.find(item => item.id === point.floorId))]
    .filter(Boolean)
    .join(' · ') || '未指定建筑'

onMounted(load)
onBeforeUnmount(() => {
  planLoader.cancel()
  releasePlan()
  deviceSearch.dispose()
})
</script>

<template>
  <FilterBar>
    <span class="site-hint">先建单位与建筑楼层，再上传平面图并标注设备；告警会带上标注位置。</span>
    <template #actions>
      <ui-button :loading="loading" @click="load"><RefreshCw />刷新</ui-button>
      <ui-button @click="downloadTemplate"><Download />导入模板</ui-button>
      <ui-button v-permission="'POST /api/v1/sites/import'" @click="openImport"><Upload />批量导入</ui-button>
      <ui-button v-permission="'POST /api/v1/sites/units'" type="primary" @click="openEditor('unit')"><Plus />新增单位</ui-button>
    </template>
  </FilterBar>
  <div v-if="loadError" class="site-error" role="alert">
    <span>{{ loadError }}</span
    ><ui-button size="small" @click="load">重新加载</ui-button>
  </div>
  <div class="site-layout">
    <nav class="site-tree" aria-label="单位建筑">
      <div v-if="tree.length" class="site-tree-head">
        <span>单位与建筑</span>
        <ui-button v-if="hasExpanded" size="small" @click="collapseAllTree">全部收起</ui-button>
      </div>
      <p v-if="!tree.length && !loading" class="site-empty">暂无单位，点击“新增单位”或批量导入。</p>
      <div v-for="u in tree" :key="u.id" class="site-tree-unit">
        <button
          type="button"
          class="site-tree-node"
          :class="{ active: selected.kind === 'unit' && selected.id === u.id }"
          :aria-expanded="isUnitOpen(u.id) ? 'true' : 'false'"
          @click="select('unit', u.id)"
        >
          <span class="site-tree-label">
            <ChevronDown v-if="isUnitOpen(u.id)" class="site-tree-caret" />
            <ChevronRight v-else class="site-tree-caret" />
            <strong>{{ u.name }}</strong>
          </span>
          <small>{{ u.buildings.length }} 栋 · {{ u.deviceCount }} 台</small>
        </button>
        <template v-if="isUnitOpen(u.id)">
          <div v-for="b in u.buildings" :key="b.id" class="site-tree-building">
            <button
              type="button"
              class="site-tree-node"
              :class="{ active: selected.kind === 'building' && selected.id === b.id }"
              :aria-expanded="isBuildingOpen(b.id) ? 'true' : 'false'"
              @click="select('building', b.id)"
            >
              <span class="site-tree-label">
                <ChevronDown v-if="isBuildingOpen(b.id)" class="site-tree-caret" />
                <ChevronRight v-else class="site-tree-caret" />
                <span>{{ b.name }}</span>
              </span>
              <small>{{ b.floors.length }} 层</small>
            </button>
            <template v-if="isBuildingOpen(b.id)">
              <button
                v-for="f in b.floors"
                :key="f.id"
                type="button"
                class="site-tree-floor"
                :class="{ active: selected.kind === 'floor' && selected.id === f.id }"
                @click="select('floor', f.id)"
              >
                <span>{{ floorLabel(f) }}</span><small v-if="f.plan">平面图</small>
              </button>
            </template>
          </div>
        </template>
      </div>
    </nav>

    <section class="site-detail">
      <ui-empty v-if="!selected.kind" description="选择左侧的单位、建筑或楼层" />
      <template v-else>
        <header class="site-detail-header">
          <div>
            <h2>
              {{
                selected.kind === 'unit'
                  ? unit?.name
                  : selected.kind === 'building'
                    ? building?.name
                    : `${building?.name || ''} · ${floorLabel(floor)}`
              }}
            </h2>
            <small v-if="selected.kind === 'unit'">{{
              [unit?.code, unit?.address, unit?.contact, unit?.phone].filter(Boolean).join(' · ') || '未填写编码、地址与联系人'
            }}</small>
            <small v-else-if="selected.kind === 'building'"
              >{{ unit?.name
              }}<template v-if="building?.aboveFloors || building?.belowFloors">
                · 地上 {{ building.aboveFloors }} 层 / 地下 {{ building.belowFloors }} 层</template
              ></small
            >
            <small v-else
              >{{ unit?.name }}<template v-if="floor?.plan"> · 平面图 {{ floor.plan.width }}×{{ floor.plan.height }}</template></small
            >
          </div>
          <div class="site-actions">
            <ui-button
              v-if="selected.kind === 'unit'"
              v-permission="'POST /api/v1/sites/buildings'"
              size="small"
              @click="openEditor('building')"
              >新增建筑</ui-button
            >
            <ui-button
              v-if="selected.kind === 'building'"
              v-permission="'POST /api/v1/sites/floors'"
              size="small"
              @click="openEditor('floor')"
              >新增楼层</ui-button
            >
            <template v-if="selected.kind === 'floor'">
              <ui-button
                v-permission="'menu:floorplan'"
                size="small"
                @click="emit('navigate', 'floorplan', { floorId: floor?.id })"
                ><Monitor />打开平面监控</ui-button
              >
              <input ref="planInput" type="file" accept="image/png,image/jpeg" hidden @change="uploadPlan" />
              <ui-button v-permission="'PUT /api/v1/sites/floors/:id/plan'" size="small" :loading="uploading" @click="planInput?.click()"
                ><Upload />{{ floor?.plan ? '更换平面图' : '上传平面图' }}</ui-button
              >
              <ui-button
                v-if="camerasEnabled && planUrl"
                v-permission="'PUT /api/v1/cameras/:id'"
                size="small"
                plain
                type="primary"
                @click="startPlaceCamera"
                ><Video />标注摄像头</ui-button
              >
            </template>
            <ui-button v-permission="'POST /api/v1/sites/points'" size="small" type="primary" @click="openEditor('point')"
              ><MapPin />标注设备</ui-button
            >
            <ui-button
              v-permission="`PUT /api/v1/sites/${kinds[selected.kind].path}/:id`"
              size="small"
              @click="openEditor(selected.kind, selected.kind === 'unit' ? unit : selected.kind === 'building' ? building : floor)"
              >编辑</ui-button
            >
            <ui-button
              v-permission="`DELETE /api/v1/sites/${kinds[selected.kind].path}/:id`"
              size="small"
              plain
              type="danger"
              @click="remove(selected.kind, selected.kind === 'unit' ? unit : selected.kind === 'building' ? building : floor)"
              >删除</ui-button
            >
          </div>
        </header>

        <div v-if="selected.kind === 'floor'" class="site-plan-wrap">
          <p v-if="placing || placingCamera" class="site-placing" role="status">
            正在标注{{ placingCamera ? '摄像头' : '设备' }}“{{
              placingCamera ? placingCamera.name : placing.name || placing.deviceName || placing.deviceId
            }}”：在平面图上点击位置，或用方向键移动十字光标后按 Enter 确定
            <ui-button
              size="small"
              @click="
                () => {
                  placing = null
                  placingCamera = null
                }
              "
              >取消标注</ui-button
            >
          </p>
          <div v-if="planLoading" class="site-plan-empty">正在加载平面图…</div>
          <div v-else-if="planError" class="site-plan-empty" role="alert">
            {{ planError }} <ui-button size="small" @click="loadPlan">重试</ui-button>
          </div>
          <div v-else-if="!planUrl" class="site-plan-empty">该楼层还没有平面图，上传 PNG 或 JPEG 图片后可在图上标注设备与摄像头位置。</div>
          <div
            v-else
            ref="planBox"
            class="site-plan"
            :class="{ placing: Boolean(placing || placingCamera) }"
            :tabindex="placing || placingCamera ? 0 : -1"
            :role="placing || placingCamera ? 'application' : undefined"
            :aria-label="placing || placingCamera ? '楼层平面图标注区：方向键移动光标，Enter 确定位置，Esc 取消' : undefined"
            @click="placeAt"
            @keydown="placeByKey"
          >
            <img :src="planUrl" alt="楼层平面图" draggable="false" />
            <span
              v-if="placing || placingCamera"
              class="site-cursor"
              :style="{ left: `${cursor.x * 100}%`, top: `${cursor.y * 100}%` }"
              aria-hidden="true"
            />
            <button
              v-for="point in placedOnPlan"
              :key="point.id"
              type="button"
              class="site-marker"
              :class="{ dragging: dragging.id === point.id }"
              :style="markerStyle(point)"
              :title="`${point.name || point.deviceName || point.deviceId}${point.componentId ? ' · 部件 ' + point.componentId : ''}`"
              @pointerdown="startDrag($event, point)"
              @click.stop
            >
              <MapPin /><span>{{ point.name || point.deviceName || point.deviceId }}</span>
            </button>
            <button
              v-for="cam in placedCamerasOnPlan"
              :key="cam.id"
              type="button"
              class="site-marker site-marker--camera"
              :class="{ dragging: draggingCamera.id === cam.id }"
              :style="cameraMarkerStyle(cam)"
              :title="`摄像头：${cam.name}（拖动调整位置）`"
              @pointerdown="startDragCamera($event, cam)"
              @click.stop
            >
              <Video /><span>{{ cam.name }}</span>
            </button>
          </div>
          <small v-if="planUrl" class="site-hint">拖动图上的设备（红色）或摄像头（蓝色）标记可调整位置；平面监控页点击摄像头可直接观看实时画面。</small>
        </div>

        <h3 class="site-section-title">设备点位 · {{ visiblePoints.length }}</h3>
        <DataTableCard
          :page="pointPage"
          :page-size="pointPageSize"
          :total="pointTotal"
          @update:page="value => (pointPage = value)"
          @update:page-size="
            value => {
              pointPageSize = value
              pointPage = 1
            }
          "
        >
          <ui-table :data="shownPoints" :empty-text="selected.kind === 'floor' ? '该楼层暂无设备点位' : '暂无设备点位'">
            <ui-table-column label="设备" min-width="180"
              ><template #default="{ row }"
                ><b>{{ row.deviceName || row.deviceId }}</b
                ><small class="site-subline"
                  >{{ row.deviceId }}<template v-if="row.componentId"> · 部件 {{ row.componentId }}</template></small
                ></template
              ></ui-table-column
            >
            <ui-table-column label="点位名称" min-width="140"
              ><template #default="{ row }">{{ row.name || '—' }}</template></ui-table-column
            >
            <ui-table-column label="建筑 / 楼层" min-width="160"
              ><template #default="{ row }"
                >{{ locationText(row)
                }}<small v-if="row.floorId" class="site-subline">{{ row.x != null ? '已在平面图标注' : '未在平面图标注' }}</small></template
              ></ui-table-column
            >
            <ui-table-column label="操作" width="210" align="right" fixed="right"
              ><template #default="{ row }"><RowActions :actions="pointActions(row)" /></template
            ></ui-table-column>
          </ui-table>
        </DataTableCard>

        <template v-if="selected.kind === 'floor' && camerasEnabled">
          <div class="site-camera-head">
            <h3 class="site-section-title">本楼层摄像头 · {{ floorCameras.length }}</h3>
            <ui-button
              v-if="planUrl"
              v-permission="'PUT /api/v1/cameras/:id'"
              size="small"
              plain
              type="primary"
              @click="startPlaceCamera"
              ><Video />选择摄像头落点</ui-button
            >
          </div>
          <div v-if="!floorCameras.length" class="site-hint">该楼层暂未标注摄像头，点击上方“选择摄像头落点”可将已有摄像头标注到本楼层平面图。</div>
          <ul v-else class="site-camera-list">
            <li v-for="cam in floorCameras" :key="cam.id" class="site-camera-item">
              <div class="site-camera-item__info">
                <Video class="site-camera-item__icon" />
                <div>
                  <strong>{{ cam.name }}</strong>
                  <small class="site-subline">
                    {{ cam.accessType === 'gb28181' ? 'GB/T 28181' : String(cam.accessType || '').toUpperCase() }}
                    · {{ cam.x != null ? `已标注 (${(cam.x * 100).toFixed(0)}%, ${(cam.y * 100).toFixed(0)}%)` : '未在平面图标注' }}
                  </small>
                </div>
              </div>
              <div class="site-camera-item__actions">
                <ui-button
                  v-if="planUrl"
                  v-permission="'PUT /api/v1/cameras/:id'"
                  size="small"
                  plain
                  type="primary"
                  @click="
                    () => {
                      placing = null
                      placingCamera = cam
                      UiMessage.info(`在平面图上点击摄像头“${cam.name}”所在位置`)
                    }
                  "
                  >{{ cam.x != null ? '重新标注' : '标注位置' }}</ui-button
                >
                <ui-button
                  v-if="cam.x != null"
                  v-permission="'PUT /api/v1/cameras/:id'"
                  size="small"
                  plain
                  type="danger"
                  @click="saveCameraPosition(cam, floor.id, null, null)"
                  >移除坐标</ui-button
                >
              </div>
            </li>
          </ul>
        </template>
      </template>
    </section>
  </div>

  <ui-dialog v-model="pickCameraDialog" title="选择要标注到本楼层的摄像头" width="min(460px, 94vw)">
    <ui-form label-position="top">
      <ui-form-item label="摄像头">
        <ui-select v-model="pickCameraId" placeholder="请选择摄像头">
          <ui-option
            v-for="cam in allCameras"
            :key="cam.id"
            :value="cam.id"
            :label="`${cam.name}（${cam.accessType === 'gb28181' ? 'GB/T 28181' : String(cam.accessType || '').toUpperCase()}${cam.floorId === floor?.id && cam.x != null ? ' · 已在本层标注' : ''}）`"
          />
        </ui-select>
      </ui-form-item>
    </ui-form>
    <template #footer>
      <ui-button @click="pickCameraDialog = false">取消</ui-button>
      <ui-button type="primary" :disabled="!pickCameraId" @click="confirmPickCamera">开始在平面图落点</ui-button>
    </template>
  </ui-dialog>

  <SiteEditorDialog
    :visible="dialog.visible"
    :kind="dialog.kind"
    :kind-label="kinds[dialog.kind]?.label || ''"
    :saving="dialog.saving"
    :error="dialog.error"
    :form="form"
    :units="data.units"
    :devices="devices"
    :devices-loading="devicesLoading"
    :point-buildings="pointBuildings"
    :point-floors="pointFloors"
    :floor-label="floorLabel"
    @close="closeEditor"
    @save="save"
    @device-search="onDeviceSearch"
  />

  <SiteImportDialog :importing="importing" @run-import="runImport" />
</template>

<style scoped>
.site-hint {
  color: var(--text-muted);
  font-size: 12px;
}
.site-error {
  display: flex;
  gap: var(--space-3);
  align-items: center;
  margin-bottom: var(--space-3);
  color: var(--danger-text);
}
.site-layout {
  display: grid;
  grid-template-columns: minmax(200px, 260px) minmax(0, 1fr);
  gap: var(--space-4);
  align-items: start;
}
.site-tree,
.site-detail {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  padding: var(--space-3);
  min-width: 0;
}
.site-tree {
  display: grid;
  gap: var(--space-2);
  max-height: calc(100vh - 220px);
  overflow: auto;
}
.site-tree .site-tree-node,
.site-tree .site-tree-floor {
  display: flex;
  justify-content: space-between;
  gap: var(--space-2);
  width: 100%;
  padding: 6px 8px;
  border: 0;
  border-radius: var(--radius-md);
  background: none;
  color: var(--text);
  text-align: left;
  cursor: pointer;
  font: inherit;
}
.site-tree .site-tree-node:hover,
.site-tree .site-tree-floor:hover {
  background: var(--surface-hover);
}
.site-tree .site-tree-node.active,
.site-tree .site-tree-floor.active {
  background: var(--primary-soft);
  color: var(--primary-text);
}
.site-tree small {
  color: var(--text-muted);
  font-size: 12px;
}
.site-tree-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  margin-bottom: var(--space-2);
  padding-bottom: var(--space-2);
  border-bottom: 1px solid var(--border);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.site-tree-head > span {
  white-space: nowrap;
  flex-shrink: 0;
  font-weight: 600;
  color: var(--text-strong);
}
.site-tree-label {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}
.site-tree-caret {
  width: 14px;
  height: 14px;
  flex: none;
  color: var(--text-muted);
}
.site-tree-building {
  padding-left: var(--space-3);
}
.site-tree button.site-tree-floor {
  padding-left: var(--space-5);
  font-size: 13px;
}
.site-empty {
  color: var(--text-muted);
  font-size: 13px;
}
.site-detail-header {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: var(--space-3);
  margin-bottom: var(--space-3);
}
.site-detail-header h2 {
  margin: 0;
  font-size: var(--font-size-lg);
}
.site-detail-header small {
  color: var(--text-muted);
}
.site-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  align-items: flex-start;
}
.site-plan-wrap {
  display: grid;
  gap: var(--space-2);
  margin-bottom: var(--space-4);
}
.site-plan-empty {
  padding: var(--space-6);
  text-align: center;
  color: var(--text-muted);
  background: var(--surface-muted);
  border: 1px dashed var(--border);
  border-radius: var(--radius-md);
}
.site-plan {
  position: relative;
  overflow: hidden;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface-muted);
  user-select: none;
  touch-action: none;
}
.site-plan.placing {
  cursor: crosshair;
  outline: 2px solid var(--primary);
}
.site-plan img {
  display: block;
  width: 100%;
  height: auto;
  pointer-events: none;
}
.site-marker {
  position: absolute;
  transform: translate(-50%, -100%);
  display: flex;
  flex-direction: column;
  align-items: center;
  border: 0;
  background: none;
  color: var(--danger);
  cursor: grab;
  padding: 0;
}
.site-marker svg {
  width: 24px;
  height: 24px;
  filter: drop-shadow(0 1px 1px rgba(0, 0, 0, 0.35));
}
.site-marker span {
  max-width: 120px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding: 2px 6px;
  font-size: 11px;
  font-weight: 500;
  color: var(--text-strong);
  background: var(--surface-elevated);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-sm);
  box-shadow: var(--shadow-sm);
}
.site-plan:focus-visible {
  outline: 3px solid var(--primary);
  outline-offset: 2px;
}
.site-cursor {
  position: absolute;
  width: 24px;
  height: 24px;
  transform: translate(-50%, -50%);
  border: 2px solid var(--primary);
  border-radius: 50%;
  box-shadow: 0 0 0 2px var(--surface);
  pointer-events: none;
}
.site-cursor::before,
.site-cursor::after {
  content: '';
  position: absolute;
  background: var(--primary);
}
.site-cursor::before {
  left: 50%;
  top: -8px;
  bottom: -8px;
  width: 2px;
  transform: translateX(-50%);
}
.site-cursor::after {
  top: 50%;
  left: -8px;
  right: -8px;
  height: 2px;
  transform: translateY(-50%);
}
.site-marker.dragging {
  cursor: grabbing;
  opacity: 0.8;
}
.site-marker--camera {
  color: var(--primary);
}
.site-camera-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  margin-top: var(--space-4);
}
.site-camera-list {
  list-style: none;
  margin: var(--space-2) 0 0;
  padding: 0;
  display: grid;
  gap: var(--space-2);
}
.site-camera-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface-inset);
}
.site-camera-item__info {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}
.site-camera-item__icon {
  width: 18px;
  height: 18px;
  color: var(--primary);
  flex: none;
}
.site-camera-item__actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
.site-placing {
  margin: 0;
  padding: var(--space-2) var(--space-3);
  background: var(--info-soft);
  color: var(--info-text);
  border-radius: var(--radius-md);
}
.site-placing button {
  border: 0;
  background: none;
  color: var(--primary-text);
  cursor: pointer;
  text-decoration: underline;
}
.site-section-title {
  margin: var(--space-2) 0;
  font-size: var(--font-size-md);
}
.site-subline {
  display: block;
  color: var(--text-muted);
  font-size: 12px;
}
.site-form-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: 0 var(--space-3);
}
.site-gap {
  margin: var(--space-3) 0;
}
.site-import-errors {
  max-height: 240px;
  overflow: auto;
  margin: var(--space-3) 0 0;
  padding-left: 20px;
  color: var(--danger-text);
  font-size: 13px;
}
@media (max-width: 760px) {
  .site-layout {
    grid-template-columns: minmax(0, 1fr);
  }
  .site-tree {
    max-height: 260px;
  }
}
</style>
