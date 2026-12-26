<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import {
  Copy,
  Link2,
  Play,
  Plus,
  Radio,
  RefreshCw,
  Search,
  Trash2,
  Video,
  Wifi
} from '@lucide/vue'
import { api, formatTime, notifyError } from '../api'
import { copyText } from '../clipboard'
import { confirmDelete } from '../deleteAction'
import { can } from '../permissions'
import { UiMessage } from '../ui/feedback.js'
import CameraPlayer from '../components/CameraPlayer.vue'
import DeviceFilterSelect from '../components/DeviceFilterSelect.vue'
import DataTableCard from '../components/layout/DataTableCard.vue'
import FilterBar from '../components/layout/FilterBar.vue'

const activeTab = ref('live')
const loading = ref(false)
const gbLoading = ref(false)
const mediaConfigured = ref(true)

const cameras = ref([])
const gbDevices = ref([])
const sipInfo = ref({ enabled: false, sipId: '', sipDomain: '', sipHost: '', sipPort: 5060 })

const sitesState = ref({ units: [], buildings: [], floors: [] })

const filterSiteId = ref('')
const filterBuildingId = ref('')
const filterAccessType = ref('')
const keyword = ref('')

// Live wall state (1 | 4 | 9)
const gridLayout = ref(4)
const wallSlots = ref([])

// Camera dialog
const cameraDialogVisible = ref(false)
const cameraSaving = ref(false)
const cameraForm = reactive({
  id: '',
  name: '',
  code: '',
  accessType: 'rtsp',
  gbDeviceId: '',
  gbChannelId: '',
  streamUrl: '',
  subStreamUrl: '',
  vendor: '',
  siteId: '',
  buildingId: '',
  floorId: '',
  enabled: true
})

// GB28181 device dialog
const gbDialogVisible = ref(false)
const gbSaving = ref(false)
const gbForm = reactive({
  id: '',
  gbDeviceId: '',
  name: '',
  vendor: '',
  transport: 'tcp_passive',
  password: '',
  siteId: '',
  buildingId: '',
  enabled: true
})

// Bindings dialog
const bindingDialogVisible = ref(false)
const bindingCamera = ref(null)
const bindingLoading = ref(false)
const bindingSaving = ref(false)
const bindingRows = ref([])

// Quick preview dialog
const previewCamera = ref(null)
const testingId = ref('')
const syncingGbId = ref('')
let syncRefreshTimer = null

const accessTypeOptions = [
  { value: 'gb28181', label: 'GB/T 28181 国标' },
  { value: 'rtsp', label: 'RTSP 直连' },
  { value: 'rtmp', label: 'RTMP 直连' },
  { value: 'hls', label: 'HLS' },
  { value: 'flv', label: 'HTTP-FLV' }
]

const targetTypeOptions = [
  { value: 'device', label: '精确设备' },
  { value: 'floor', label: '同楼层' },
  { value: 'building', label: '同建筑' },
  { value: 'unit', label: '同单位' }
]

const unitNameMap = computed(() => Object.fromEntries((sitesState.value.units || []).map(u => [u.id, u.name])))
const buildingNameMap = computed(() => Object.fromEntries((sitesState.value.buildings || []).map(b => [b.id, b.name])))
const floorNameMap = computed(() => Object.fromEntries((sitesState.value.floors || []).map(f => [f.id, f.name])))

const filterBuildings = computed(() =>
  (sitesState.value.buildings || []).filter(b => !filterSiteId.value || b.unitId === filterSiteId.value)
)
const formBuildings = computed(() =>
  (sitesState.value.buildings || []).filter(b => !cameraForm.siteId || b.unitId === cameraForm.siteId)
)
const formFloors = computed(() =>
  (sitesState.value.floors || []).filter(f => !cameraForm.buildingId || f.buildingId === cameraForm.buildingId)
)
const gbFormBuildings = computed(() =>
  (sitesState.value.buildings || []).filter(b => !gbForm.siteId || b.unitId === gbForm.siteId)
)

const filteredCameras = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return cameras.value.filter(c => {
    if (filterSiteId.value && c.siteId !== filterSiteId.value) return false
    if (filterBuildingId.value && c.buildingId !== filterBuildingId.value) return false
    if (filterAccessType.value && c.accessType !== filterAccessType.value) return false
    if (!kw) return true
    return [c.name, c.code, c.gbDeviceId, c.gbChannelId, c.vendor].join(' ').toLowerCase().includes(kw)
  })
})

const wallCameras = computed(() => {
  const byId = new Map(cameras.value.map(c => [c.id, c]))
  return wallSlots.value.map(id => byId.get(id)).filter(Boolean).slice(0, gridLayout.value)
})

function locationLabel(item) {
  return [unitNameMap.value[item.siteId], buildingNameMap.value[item.buildingId], floorNameMap.value[item.floorId]]
    .filter(Boolean)
    .join(' / ') || '未关联位置'
}

function statusTagType(status) {
  if (status === 'online') return 'success'
  if (status === 'offline') return 'danger'
  return 'info'
}

function statusLabel(status) {
  if (status === 'online') return '在线'
  if (status === 'offline') return '离线'
  return '未知'
}

function accessTypeLabel(type) {
  return accessTypeOptions.find(o => o.value === type)?.label || type
}

async function loadMeta() {
  if (!can('menu:sites') && !can('menu:cameras')) return
  try {
    const res = await api('/api/v1/sites')
    sitesState.value = res || { units: [], buildings: [], floors: [] }
  } catch {
    /* 站点插件未启用或无权时保持空选项 */
  }
}

async function loadCameras() {
  loading.value = true
  try {
    const res = await api('/api/v1/cameras')
    cameras.value = res.items || []
    mediaConfigured.value = res.mediaConfigured !== false
    if (!wallSlots.value.length && cameras.value.length) {
      wallSlots.value = cameras.value
        .filter(c => c.enabled)
        .slice(0, gridLayout.value)
        .map(c => c.id)
    }
  } catch (err) {
    notifyError(err)
  } finally {
    loading.value = false
  }
}

async function loadGBDevices() {
  gbLoading.value = true
  try {
    const res = await api('/api/v1/cameras/gb-devices')
    gbDevices.value = res.items || []
    if (res.sipInfo) sipInfo.value = res.sipInfo
  } catch (err) {
    notifyError(err)
  } finally {
    gbLoading.value = false
  }
}

async function refreshAll() {
  await Promise.all([loadCameras(), loadGBDevices()])
}

function toggleWallCamera(id) {
  const idx = wallSlots.value.indexOf(id)
  if (idx >= 0) {
    wallSlots.value = wallSlots.value.filter(v => v !== id)
    return
  }
  const next = [...wallSlots.value, id]
  if (next.length > gridLayout.value) {
    next.shift()
  }
  wallSlots.value = next
}

function openCameraDialog(cam = null) {
  Object.assign(cameraForm, {
    id: cam?.id || '',
    name: cam?.name || '',
    code: cam?.code || '',
    accessType: cam?.accessType || 'rtsp',
    gbDeviceId: cam?.gbDeviceId || '',
    gbChannelId: cam?.gbChannelId || '',
    streamUrl: '',
    subStreamUrl: '',
    vendor: cam?.vendor || '',
    siteId: cam?.siteId || '',
    buildingId: cam?.buildingId || '',
    floorId: cam?.floorId || '',
    enabled: cam ? cam.enabled !== false : true
  })
  cameraDialogVisible.value = true
}

async function saveCameraForm() {
  if (cameraSaving.value) return
  cameraSaving.value = true
  try {
    const { id, ...payload } = cameraForm
    const url = id ? `/api/v1/cameras/${encodeURIComponent(id)}` : '/api/v1/cameras'
    await api(url, { method: id ? 'PUT' : 'POST', body: JSON.stringify(payload) })
    cameraDialogVisible.value = false
    UiMessage.success(id ? '摄像头已更新' : '摄像头已添加')
    await loadCameras()
  } catch (err) {
    notifyError(err)
  } finally {
    cameraSaving.value = false
  }
}

async function removeCamera(cam) {
  await confirmDelete({
    label: cam.name,
    path: `/api/v1/cameras/${encodeURIComponent(cam.id)}`,
    warning: '删除后该摄像头的报警联动绑定也将一并移除。',
    onDeleted: loadCameras
  })
}

async function testCameraConn(cam) {
  if (testingId.value) return
  testingId.value = cam.id
  try {
    const updated = await api(`/api/v1/cameras/${encodeURIComponent(cam.id)}/test`, { method: 'POST' })
    UiMessage[updated.status === 'online' ? 'success' : 'warning'](
      updated.status === 'online' ? `${cam.name} 拉流测试正常` : `${cam.name} 未能拉取到有效流：${updated.lastError || '请检查地址或设备状态'}`
    )
    await loadCameras()
  } catch (err) {
    notifyError(err)
    await loadCameras()
  } finally {
    testingId.value = ''
  }
}

function openGBDialog(dev = null) {
  Object.assign(gbForm, {
    id: dev?.id || '',
    gbDeviceId: dev?.gbDeviceId || '',
    name: dev?.name || '',
    vendor: dev?.vendor || '',
    transport: dev?.transport || 'tcp_passive',
    password: '',
    siteId: dev?.siteId || '',
    buildingId: dev?.buildingId || '',
    enabled: dev ? dev.enabled !== false : true
  })
  gbDialogVisible.value = true
}

async function saveGBForm() {
  if (gbSaving.value) return
  gbSaving.value = true
  try {
    const { id, ...payload } = gbForm
    const url = id ? `/api/v1/cameras/gb-devices/${encodeURIComponent(id)}` : '/api/v1/cameras/gb-devices'
    await api(url, { method: id ? 'PUT' : 'POST', body: JSON.stringify(payload) })
    gbDialogVisible.value = false
    UiMessage.success(id ? '国标设备已更新' : '国标设备已登记')
    await loadGBDevices()
  } catch (err) {
    notifyError(err)
  } finally {
    gbSaving.value = false
  }
}

async function removeGBDevice(dev) {
  await confirmDelete({
    label: `${dev.name} (${dev.gbDeviceId})`,
    path: `/api/v1/cameras/gb-devices/${encodeURIComponent(dev.id)}`,
    warning: '删除后该国标设备将无法再注册上线。',
    onDeleted: loadGBDevices
  })
}

async function syncCatalog(dev) {
  if (syncingGbId.value) return
  syncingGbId.value = dev.id
  try {
    await api(`/api/v1/cameras/gb-devices/${encodeURIComponent(dev.id)}/sync-catalog`, { method: 'POST' })
    UiMessage.success('已下发目录查询指令，请稍后刷新查看新通道')
    clearTimeout(syncRefreshTimer)
    syncRefreshTimer = setTimeout(() => void loadCameras(), 1500)
  } catch (err) {
    notifyError(err)
  } finally {
    syncingGbId.value = ''
  }
}

async function openBindings(cam) {
  bindingCamera.value = cam
  bindingDialogVisible.value = true
  bindingLoading.value = true
  try {
    const res = await api(`/api/v1/cameras/${encodeURIComponent(cam.id)}/bindings`)
    bindingRows.value = (res.items || []).map(b => ({
      targetType: b.targetType,
      targetId: b.targetId,
      priority: b.priority || 100,
      autoPopup: b.autoPopup !== false
    }))
  } catch (err) {
    notifyError(err)
    bindingRows.value = []
  } finally {
    bindingLoading.value = false
  }
}

function addBindingRow() {
  bindingRows.value.push({ targetType: 'device', targetId: '', priority: (bindingRows.value.length + 1) * 10, autoPopup: true })
}

function removeBindingRow(idx) {
  bindingRows.value.splice(idx, 1)
}

const bindingTargetOptions = computed(() => ({
  floor: (sitesState.value.floors || []).map(f => ({
    value: f.id,
    label: `${buildingNameMap.value[f.buildingId] ? buildingNameMap.value[f.buildingId] + ' / ' : ''}${f.name}`
  })),
  building: (sitesState.value.buildings || []).map(b => ({
    value: b.id,
    label: `${unitNameMap.value[b.unitId] ? unitNameMap.value[b.unitId] + ' / ' : ''}${b.name}`
  })),
  unit: (sitesState.value.units || []).map(u => ({ value: u.id, label: u.name }))
}))

function targetOptionsFor(type) {
  return bindingTargetOptions.value[type] || []
}

async function saveBindings() {
  if (!bindingCamera.value || bindingSaving.value) return
  bindingSaving.value = true
  try {
    const valid = bindingRows.value.filter(r => r.targetType && r.targetId)
    await api(`/api/v1/cameras/${encodeURIComponent(bindingCamera.value.id)}/bindings`, {
      method: 'PUT',
      body: JSON.stringify({ bindings: valid })
    })
    bindingDialogVisible.value = false
    UiMessage.success('报警联动绑定已保存')
  } catch (err) {
    notifyError(err)
  } finally {
    bindingSaving.value = false
  }
}

async function copyField(text, label) {
  if (!text) return
  if (await copyText(String(text))) UiMessage.success(`${label}已复制`)
}

onMounted(() => {
  void loadMeta()
  void refreshAll()
})

onBeforeUnmount(() => {
  clearTimeout(syncRefreshTimer)
})
</script>

<template>
  <div class="cameras-page">
    <ui-alert v-if="!mediaConfigured" type="warning" :closable="false" show-icon class="cameras-banner">
      <template #title>当前尚未配置流媒体网关（IOT_ZLM_URL），可先维护摄像头台账与报警联动绑定；启动 <code>docker compose --profile video up -d</code> 并配置 <code>IOT_ZLM_URL</code> 后即可实时直播与抓拍。</template>
    </ui-alert>

    <ui-tabs v-model="activeTab">
      <ui-tab-pane name="live" label="实时监看">
        <div class="live-wall-toolbar">
          <div class="live-wall-filters">
            <ui-select
              v-model="filterSiteId"
              class="cam-select"
              clearable
              placeholder="全部单位"
              @change="filterBuildingId = ''"
            >
              <ui-option v-for="u in sitesState.units" :key="u.id" :value="u.id" :label="u.name" />
            </ui-select>
            <ui-select v-model="filterBuildingId" class="cam-select" clearable placeholder="全部建筑">
              <ui-option v-for="b in filterBuildings" :key="b.id" :value="b.id" :label="b.name" />
            </ui-select>
            <ui-input v-model="keyword" class="cam-search" clearable placeholder="搜索摄像头名称或编码">
              <template #prefix><Search /></template>
            </ui-input>
          </div>
          <div class="live-wall-layouts">
            <ui-button :type="gridLayout === 1 ? 'primary' : 'default'" size="small" plain @click="gridLayout = 1">单画面</ui-button>
            <ui-button :type="gridLayout === 4 ? 'primary' : 'default'" size="small" plain @click="gridLayout = 4">四宫格</ui-button>
            <ui-button :type="gridLayout === 9 ? 'primary' : 'default'" size="small" plain @click="gridLayout = 9">九宫格</ui-button>
            <ui-button size="small" :loading="loading" @click="refreshAll"><RefreshCw />刷新</ui-button>
          </div>
        </div>

        <div class="live-wall-body">
          <aside class="live-wall-sidebar">
            <div class="live-wall-sidebar__head">
              <strong>摄像头列表（{{ filteredCameras.length }}）</strong>
              <span>点击上墙/移除</span>
            </div>
            <div v-if="!filteredCameras.length" class="live-wall-sidebar__empty">暂无摄像头，请先在「摄像头台账」或「国标 GB/T 28181」中添加。</div>
            <ul v-else class="live-wall-list">
              <li v-for="cam in filteredCameras" :key="cam.id">
                <button
                  type="button"
                  class="live-wall-item"
                  :class="{ active: wallSlots.includes(cam.id), disabled: !cam.enabled }"
                  @click="toggleWallCamera(cam.id)"
                >
                  <span class="live-wall-item__top">
                    <Video class="live-wall-item__icon" />
                    <strong class="live-wall-item__name">{{ cam.name }}</strong>
                    <ui-tag size="small" round :type="statusTagType(cam.status)">{{ statusLabel(cam.status) }}</ui-tag>
                  </span>
                  <span class="live-wall-item__meta">{{ accessTypeLabel(cam.accessType) }} · {{ locationLabel(cam) }}</span>
                </button>
              </li>
            </ul>
          </aside>

          <div class="live-wall-grid" :class="`cols-${gridLayout}`">
            <template v-if="wallCameras.length && mediaConfigured">
              <CameraPlayer
                v-for="cam in wallCameras"
                :key="cam.id"
                :camera-id="cam.id"
                :camera-name="cam.name"
                :has-sub-stream="cam.hasSubStreamUrl"
                :initial-profile="gridLayout > 1 && cam.hasSubStreamUrl ? 'sub' : 'main'"
                :compact="gridLayout > 1"
              />
            </template>
            <div v-else class="live-wall-empty">
              <ui-empty :description="mediaConfigured ? '请从左侧点选摄像头开启实时监看' : '流媒体网关未配置，暂无法播放实时画面'" />
            </div>
          </div>
        </div>
      </ui-tab-pane>

      <ui-tab-pane name="inventory" label="摄像头台账与联动">
        <FilterBar>
          <ui-select v-model="filterSiteId" class="cam-select" clearable placeholder="全部单位" @change="filterBuildingId = ''">
            <ui-option v-for="u in sitesState.units" :key="u.id" :value="u.id" :label="u.name" />
          </ui-select>
          <ui-select v-model="filterBuildingId" class="cam-select" clearable placeholder="全部建筑">
            <ui-option v-for="b in filterBuildings" :key="b.id" :value="b.id" :label="b.name" />
          </ui-select>
          <ui-select v-model="filterAccessType" class="cam-select" clearable placeholder="全部接入类型">
            <ui-option v-for="opt in accessTypeOptions" :key="opt.value" :value="opt.value" :label="opt.label" />
          </ui-select>
          <ui-input v-model="keyword" class="cam-search" clearable placeholder="搜索名称、编码、国标通道或厂商">
            <template #prefix><Search /></template>
          </ui-input>
          <template #actions>
            <ui-button :loading="loading" @click="loadCameras"><RefreshCw />刷新</ui-button>
            <ui-button v-permission="'POST /api/v1/cameras'" type="primary" @click="openCameraDialog()"><Plus />新增摄像头</ui-button>
          </template>
        </FilterBar>

        <DataTableCard :title="`摄像头台账 · 共 ${filteredCameras.length} 路`">
          <ui-table v-loading="loading" :data="filteredCameras" stripe>
            <ui-table-column label="摄像头" min-width="200">
              <template #default="{ row }">
                <b>{{ row.name }}</b>
                <small class="subline">{{ row.accessType === 'gb28181' ? `${row.gbDeviceId} / ${row.gbChannelId}` : row.streamUrl || row.code || '—' }}</small>
              </template>
            </ui-table-column>
            <ui-table-column label="接入方式" width="140">
              <template #default="{ row }">
                <ui-tag size="small" round :type="row.accessType === 'gb28181' ? 'success' : 'info'">{{ accessTypeLabel(row.accessType) }}</ui-tag>
              </template>
            </ui-table-column>
            <ui-table-column label="所属位置" min-width="180">
              <template #default="{ row }">{{ locationLabel(row) }}</template>
            </ui-table-column>
            <ui-table-column label="状态" width="100">
              <template #default="{ row }">
                <ui-tag size="small" round :type="statusTagType(row.status)">{{ statusLabel(row.status) }}</ui-tag>
              </template>
            </ui-table-column>
            <ui-table-column label="启用" width="80" align="center">
              <template #default="{ row }">{{ row.enabled ? '是' : '否' }}</template>
            </ui-table-column>
            <ui-table-column label="操作" width="320" fixed="right">
              <template #default="{ row }">
                <div class="cam-row-actions">
                  <ui-button size="small" plain type="primary" :disabled="!mediaConfigured || !row.enabled" @click="previewCamera = row"
                    ><Play />预览</ui-button
                  >
                  <ui-button
                    v-permission="'PUT /api/v1/cameras/:id/bindings'"
                    size="small"
                    plain
                    @click="openBindings(row)"
                    ><Link2 />报警联动</ui-button
                  >
                  <ui-button
                    v-permission="'POST /api/v1/cameras/:id/test'"
                    size="small"
                    :loading="testingId === row.id"
                    :disabled="!mediaConfigured"
                    @click="testCameraConn(row)"
                    ><Wifi />测流</ui-button
                  >
                  <ui-button v-permission="'PUT /api/v1/cameras/:id'" size="small" @click="openCameraDialog(row)">编辑</ui-button>
                  <ui-button v-permission="'DELETE /api/v1/cameras/:id'" size="small" plain type="danger" @click="removeCamera(row)"
                    ><Trash2
                  /></ui-button>
                </div>
              </template>
            </ui-table-column>
            <template #empty><ui-empty description="暂无摄像头" /></template>
          </ui-table>
        </DataTableCard>
      </ui-tab-pane>

      <ui-tab-pane name="gb28181" label="国标 GB/T 28181 设备">
        <div class="sip-info-card">
          <div class="sip-info-card__head">
            <div class="sip-info-card__title">
              <Radio class="sip-info-card__icon" />
              <strong>平台 SIP 注册参数（摄像头 / NVR 端配置）</strong>
              <ui-tag size="small" round :type="sipInfo.enabled ? 'success' : 'warning'">
                {{ sipInfo.enabled ? 'SIP 监听运行中' : 'SIP 未启用' }}
              </ui-tag>
            </div>
            <div class="sip-info-card__actions">
              <ui-button size="small" :loading="gbLoading" @click="loadGBDevices"><RefreshCw />刷新</ui-button>
              <ui-button v-permission="'POST /api/v1/cameras/gb-devices'" size="small" type="primary" @click="openGBDialog()"
                ><Plus />登记国标设备</ui-button
              >
            </div>
          </div>
          <div class="sip-info-grid">
            <div class="sip-info-item">
              <span>SIP 服务器 ID</span>
              <code>{{ sipInfo.sipId || '未配置' }}</code>
              <button type="button" class="sip-copy-btn" @click="copyField(sipInfo.sipId, 'SIP ID')"><Copy /></button>
            </div>
            <div class="sip-info-item">
              <span>SIP 国标域</span>
              <code>{{ sipInfo.sipDomain || '未配置' }}</code>
              <button type="button" class="sip-copy-btn" @click="copyField(sipInfo.sipDomain, 'SIP 域')"><Copy /></button>
            </div>
            <div class="sip-info-item">
              <span>SIP 服务器地址与端口</span>
              <code>{{ sipInfo.sipHost || '宿主机内网 IP' }}:{{ sipInfo.sipPort || 5060 }}（UDP / TCP）</code>
              <button type="button" class="sip-copy-btn" @click="copyField(`${sipInfo.sipHost}:${sipInfo.sipPort}`, 'SIP 地址')"><Copy /></button>
            </div>
          </div>
        </div>

        <DataTableCard :title="`已登记国标设备 · 共 ${gbDevices.length} 台`">
          <ui-table v-loading="gbLoading" :data="gbDevices" stripe>
            <ui-table-column label="设备名称" min-width="180">
              <template #default="{ row }">
                <b>{{ row.name }}</b>
                <small class="subline">{{ row.gbDeviceId }}</small>
              </template>
            </ui-table-column>
            <ui-table-column label="传输模式" width="120">
              <template #default="{ row }">{{ row.transport === 'udp' ? 'UDP' : 'TCP 被动' }}</template>
            </ui-table-column>
            <ui-table-column label="注册来源" min-width="150">
              <template #default="{ row }">{{ row.remoteIp ? `${row.remoteIp}:${row.remotePort}` : '等待注册' }}</template>
            </ui-table-column>
            <ui-table-column label="最近心跳" min-width="160">
              <template #default="{ row }">{{ row.lastHeartbeatAt ? formatTime(row.lastHeartbeatAt) : '—' }}</template>
            </ui-table-column>
            <ui-table-column label="状态" width="96">
              <template #default="{ row }">
                <ui-tag size="small" round :type="statusTagType(row.status)">{{ statusLabel(row.status) }}</ui-tag>
              </template>
            </ui-table-column>
            <ui-table-column label="操作" width="260" fixed="right">
              <template #default="{ row }">
                <div class="cam-row-actions">
                  <ui-button
                    v-permission="'POST /api/v1/cameras/gb-devices/:id/sync-catalog'"
                    size="small"
                    plain
                    type="primary"
                    :loading="syncingGbId === row.id"
                    :disabled="row.status !== 'online'"
                    @click="syncCatalog(row)"
                    >同步通道</ui-button
                  >
                  <ui-button v-permission="'PUT /api/v1/cameras/gb-devices/:id'" size="small" @click="openGBDialog(row)">编辑</ui-button>
                  <ui-button v-permission="'DELETE /api/v1/cameras/gb-devices/:id'" size="small" plain type="danger" @click="removeGBDevice(row)"
                    ><Trash2
                  /></ui-button>
                </div>
              </template>
            </ui-table-column>
            <template #empty><ui-empty description="尚未登记国标 IPC 或 NVR 设备" /></template>
          </ui-table>
        </DataTableCard>
      </ui-tab-pane>
    </ui-tabs>

    <!-- Camera Add/Edit Dialog -->
    <ui-dialog v-model="cameraDialogVisible" :title="cameraForm.id ? '编辑摄像头' : '新增摄像头'" width="540px">
      <div class="cam-form">
        <div class="cam-form-row">
          <label>摄像头名称 *</label>
          <ui-input v-model="cameraForm.name" placeholder="例如：研发楼 1F 大厅东侧球机" />
        </div>
        <div class="cam-form-grid">
          <div class="cam-form-row">
            <label>接入方式 *</label>
            <ui-select v-model="cameraForm.accessType">
              <ui-option v-for="opt in accessTypeOptions" :key="opt.value" :value="opt.value" :label="opt.label" />
            </ui-select>
          </div>
          <div class="cam-form-row">
            <label>厂商</label>
            <ui-input v-model="cameraForm.vendor" placeholder="海康 / 大华 / 宇视" />
          </div>
        </div>
        <template v-if="cameraForm.accessType === 'gb28181'">
          <div class="cam-form-grid">
            <div class="cam-form-row">
              <label>国标设备编号（20位）*</label>
              <ui-input v-model="cameraForm.gbDeviceId" placeholder="34020000001320000001" />
            </div>
            <div class="cam-form-row">
              <label>国标通道编号（20位）*</label>
              <ui-input v-model="cameraForm.gbChannelId" placeholder="34020000001320000001" />
            </div>
          </div>
        </template>
        <template v-else>
          <div class="cam-form-row">
            <label>主码流地址 {{ cameraForm.id ? '（留空保持原加密地址）' : '*' }}</label>
            <ui-input v-model="cameraForm.streamUrl" placeholder="rtsp://admin:password@192.168.1.50:554/Streaming/Channels/101" />
          </div>
          <div class="cam-form-row">
            <label>子码流地址（可选，多画面/告警小窗更省带宽）</label>
            <ui-input v-model="cameraForm.subStreamUrl" placeholder="rtsp://admin:password@192.168.1.50:554/Streaming/Channels/102" />
          </div>
        </template>
        <div class="cam-form-grid-3">
          <div class="cam-form-row">
            <label>所属单位</label>
            <ui-select v-model="cameraForm.siteId" clearable placeholder="选择单位" @change="cameraForm.buildingId = ''; cameraForm.floorId = ''">
              <ui-option v-for="u in sitesState.units" :key="u.id" :value="u.id" :label="u.name" />
            </ui-select>
          </div>
          <div class="cam-form-row">
            <label>所属建筑</label>
            <ui-select v-model="cameraForm.buildingId" clearable placeholder="选择建筑" @change="cameraForm.floorId = ''">
              <ui-option v-for="b in formBuildings" :key="b.id" :value="b.id" :label="b.name" />
            </ui-select>
          </div>
          <div class="cam-form-row">
            <label>所属楼层</label>
            <ui-select v-model="cameraForm.floorId" clearable placeholder="选择楼层">
              <ui-option v-for="f in formFloors" :key="f.id" :value="f.id" :label="f.name" />
            </ui-select>
          </div>
        </div>
        <div class="cam-form-inline">
          <span>启用状态</span>
          <ui-switch v-model="cameraForm.enabled" active-text="启用" inactive-text="停用" />
        </div>
      </div>
      <template #footer>
        <ui-button @click="cameraDialogVisible = false">取消</ui-button>
        <ui-button type="primary" :loading="cameraSaving" @click="saveCameraForm">保存</ui-button>
      </template>
    </ui-dialog>

    <!-- GB28181 Device Dialog -->
    <ui-dialog v-model="gbDialogVisible" :title="gbForm.id ? '编辑国标设备' : '登记国标设备'" width="500px">
      <div class="cam-form">
        <div class="cam-form-row">
          <label>国标设备编号（20位 SIP ID）*</label>
          <ui-input v-model="gbForm.gbDeviceId" placeholder="34020000001320000001" />
        </div>
        <div class="cam-form-row">
          <label>设备名称 *</label>
          <ui-input v-model="gbForm.name" placeholder="例如：消控室 16 路海康 NVR" />
        </div>
        <div class="cam-form-grid">
          <div class="cam-form-row">
            <label>厂商</label>
            <ui-input v-model="gbForm.vendor" placeholder="海康 / 大华 / 宇视" />
          </div>
          <div class="cam-form-row">
            <label>RTP 传输模式</label>
            <ui-select v-model="gbForm.transport">
              <ui-option value="tcp_passive" label="TCP 被动（推荐）" />
              <ui-option value="udp" label="UDP" />
            </ui-select>
          </div>
        </div>
        <div class="cam-form-row">
          <label>独立认证密码（留空则使用平台默认国标口令）</label>
          <ui-input v-model="gbForm.password" type="password" placeholder="可选，加密存储不回显" />
        </div>
        <div class="cam-form-grid">
          <div class="cam-form-row">
            <label>所属单位</label>
            <ui-select v-model="gbForm.siteId" clearable placeholder="选择单位" @change="gbForm.buildingId = ''">
              <ui-option v-for="u in sitesState.units" :key="u.id" :value="u.id" :label="u.name" />
            </ui-select>
          </div>
          <div class="cam-form-row">
            <label>所属建筑</label>
            <ui-select v-model="gbForm.buildingId" clearable placeholder="选择建筑">
              <ui-option v-for="b in gbFormBuildings" :key="b.id" :value="b.id" :label="b.name" />
            </ui-select>
          </div>
        </div>
        <div class="cam-form-inline">
          <span>允许注册上线</span>
          <ui-switch v-model="gbForm.enabled" active-text="允许" inactive-text="禁用" />
        </div>
      </div>
      <template #footer>
        <ui-button @click="gbDialogVisible = false">取消</ui-button>
        <ui-button type="primary" :loading="gbSaving" @click="saveGBForm">保存</ui-button>
      </template>
    </ui-dialog>

    <!-- Bindings Dialog -->
    <ui-dialog v-model="bindingDialogVisible" :title="`报警联动绑定 · ${bindingCamera?.name || ''}`" width="640px">
      <div v-loading="bindingLoading" class="binding-editor">
        <p class="binding-editor__hint">
          告警触发时按「精确设备 &gt; 同楼层 &gt; 同建筑」自动匹配最多 4 路关联摄像头；即使不逐台绑定设备，也可直接绑定楼层或设置摄像头所属楼层实现自动联动。
        </p>
        <div v-for="(row, idx) in bindingRows" :key="idx" class="binding-row">
          <ui-select v-model="row.targetType" class="binding-row__type" @change="row.targetId = ''">
            <ui-option v-for="opt in targetTypeOptions" :key="opt.value" :value="opt.value" :label="opt.label" />
          </ui-select>
          <DeviceFilterSelect
            v-if="row.targetType === 'device'"
            v-model="row.targetId"
            class="binding-row__target"
            placeholder="搜索并选择联动设备"
          />
          <ui-select v-else v-model="row.targetId" class="binding-row__target" placeholder="选择联动目标">
            <ui-option v-for="opt in targetOptionsFor(row.targetType)" :key="opt.value" :value="opt.value" :label="opt.label" />
          </ui-select>
          <ui-input v-model.number="row.priority" type="number" class="binding-row__prio" placeholder="优先级" />
          <ui-button size="small" plain type="danger" @click="removeBindingRow(idx)"><Trash2 /></ui-button>
        </div>
        <ui-button size="small" plain type="primary" @click="addBindingRow"><Plus />添加联动目标</ui-button>
      </div>
      <template #footer>
        <ui-button @click="bindingDialogVisible = false">取消</ui-button>
        <ui-button type="primary" :loading="bindingSaving" @click="saveBindings">保存联动</ui-button>
      </template>
    </ui-dialog>

    <!-- Single Camera Preview Dialog -->
    <ui-dialog
      :model-value="Boolean(previewCamera)"
      :title="`实时预览 · ${previewCamera?.name || ''}`"
      width="min(780px, calc(100vw - 24px))"
      @update:model-value="
        v => {
          if (!v) previewCamera = null
        }
      "
    >
      <CameraPlayer
        v-if="previewCamera"
        :camera-id="previewCamera.id"
        :camera-name="previewCamera.name"
        :has-sub-stream="previewCamera.hasSubStreamUrl"
      />
      <template #footer>
        <ui-button @click="previewCamera = null">关闭</ui-button>
      </template>
    </ui-dialog>
  </div>
</template>

<style scoped>
.cameras-page {
  display: grid;
  gap: 14px;
  min-width: 0;
}
.cameras-banner {
  margin-bottom: 2px;
}
.cam-select {
  width: 150px;
  flex: 0 0 150px;
}
.cam-search {
  width: 220px;
  flex: 0 0 220px;
}
.cam-row-actions {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.live-wall-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 10px;
  margin-bottom: 12px;
}
.live-wall-filters,
.live-wall-layouts {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.live-wall-body {
  display: grid;
  grid-template-columns: 280px minmax(0, 1fr);
  gap: 14px;
  align-items: start;
}
.live-wall-sidebar {
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface);
  overflow: hidden;
  min-width: 0;
}
.live-wall-sidebar__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 12px;
  border-bottom: 1px solid var(--border);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.live-wall-sidebar__head strong {
  color: var(--text-strong);
  font-size: var(--font-size-sm);
}
.live-wall-sidebar__empty {
  padding: 20px 14px;
  color: var(--text-muted);
  font-size: var(--font-size-xs);
  line-height: 1.5;
}
.live-wall-list {
  list-style: none;
  margin: 0;
  padding: 8px;
  max-height: 62vh;
  overflow-y: auto;
  overflow-x: hidden;
  display: grid;
  gap: 6px;
}
.live-wall-list li {
  min-width: 0;
}
.live-wall-item {
  width: 100%;
  min-width: 0;
  overflow: hidden;
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-inset);
  text-align: left;
  cursor: pointer;
}
.live-wall-item.active {
  border-color: var(--primary);
  background: var(--primary-soft);
}
.live-wall-item.disabled {
  opacity: 0.55;
}
.live-wall-item__top {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.live-wall-item__icon {
  width: 14px;
  height: 14px;
  color: var(--primary-text);
  flex-shrink: 0;
}
.live-wall-item__name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-strong);
  font-size: var(--font-size-xs);
}
.live-wall-item__meta {
  color: var(--text-muted);
  font-size: 11px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.live-wall-grid {
  display: grid;
  gap: 10px;
  min-width: 0;
}
.live-wall-grid.cols-1 {
  grid-template-columns: 1fr;
}
.live-wall-grid.cols-4 {
  grid-template-columns: repeat(2, minmax(0, 1fr));
}
.live-wall-grid.cols-9 {
  grid-template-columns: repeat(3, minmax(0, 1fr));
}
.live-wall-empty {
  grid-column: 1 / -1;
  padding: 48px 16px;
  border: 1px dashed var(--border);
  border-radius: var(--radius-md);
  background: var(--surface);
}
.sip-info-card {
  display: grid;
  gap: 10px;
  padding: 14px 16px;
  margin-bottom: 14px;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface);
}
.sip-info-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
}
.sip-info-card__title {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  color: var(--text-strong);
}
.sip-info-card__icon {
  width: 16px;
  height: 16px;
  color: var(--primary-text);
}
.sip-info-card__actions {
  display: inline-flex;
  gap: 8px;
}
.sip-info-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
}
.sip-info-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-inset);
  font-size: var(--font-size-xs);
}
.sip-info-item span {
  color: var(--text-muted);
  white-space: nowrap;
}
.sip-info-item code {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--text-strong);
  font-family: var(--font-mono, monospace);
}
.sip-copy-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
}
.sip-copy-btn:hover {
  color: var(--primary-text);
}
.sip-copy-btn svg {
  width: 13px;
  height: 13px;
}
.cam-form {
  display: grid;
  gap: 12px;
}
.cam-form-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}
.cam-form-grid-3 {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
}
.cam-form-row {
  display: grid;
  gap: 5px;
}
.cam-form-row label {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}
.cam-form-inline {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding-top: 4px;
  font-size: var(--font-size-sm);
  color: var(--text-strong);
}
.binding-editor {
  display: grid;
  gap: 10px;
}
.binding-editor__hint {
  margin: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: 1.5;
}
.binding-row {
  display: grid;
  grid-template-columns: 120px minmax(0, 1fr) 90px auto;
  gap: 8px;
  align-items: center;
}
@media (max-width: 960px) {
  .live-wall-body {
    grid-template-columns: 1fr;
  }
  .sip-info-grid {
    grid-template-columns: 1fr;
  }
  .live-wall-grid.cols-4,
  .live-wall-grid.cols-9 {
    grid-template-columns: 1fr;
  }
}
</style>
