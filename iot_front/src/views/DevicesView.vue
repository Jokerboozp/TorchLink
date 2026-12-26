<script setup>
import { takeNavigation } from '../router/paths'
import { computed, defineAsyncComponent, onBeforeUnmount, onMounted, reactive, ref, toRef, watch } from 'vue'
import { UiMessage } from '../ui/feedback.js'
import { api, apiAll, formatTime, isAbort, notifyError } from '../api'
import { useListLoader } from '../composables/useListLoader'
import { usePagedList } from '../composables/usePagedList'
import { useDeviceSearch } from '../composables/useDeviceSearch'
import { errorMessage } from '../presentation'
import { usePageState } from '../composables/usePageState.js'
import { confirmClose, trackDialogForm } from '../composables/unsavedGuard.js'
import { confirmDelete, confirmed } from '../deleteAction'
import { can } from '../permissions'
import {
  businessStatuses,
  businessStatusTones,
  categories,
  connectionStatuses,
  dataStatuses,
  deviceRoles,
  enabledStatuses,
  enabledStatusTones,
  label,
  tone
} from '../labels'
import { AlarmSmoke, ChevronDown, Cpu, Droplets, Flame, LayoutGrid, List, Plus, Radio, RefreshCw, Router, Search, Zap } from '@lucide/vue'
import DataTableCard from '../components/layout/DataTableCard.vue'
import RowActions from '../components/layout/RowActions.vue'
import StatusDot from '../components/layout/StatusDot.vue'
const DeviceConnection = defineAsyncComponent(() => import('../components/DeviceConnection.vue'))
import DeviceCredentialDialog from '../components/devices/DeviceCredentialDialog.vue'
import DeviceEditDialog from '../components/devices/DeviceEditDialog.vue'
const DeviceOnboarding = defineAsyncComponent(() => import('../components/DeviceOnboarding.vue'))
const DeviceBatchOnboarding = defineAsyncComponent(() => import('../components/DeviceBatchOnboarding.vue'))
import { copyText } from '../clipboard'
import { useRealtime } from '../composables/useRealtime'

const emit = defineEmits(['navigate'])
const connectionDevice = ref('')
const onboardingProductId = ref('')
const onboarding = ref(false),
  onboardingDraftId = ref(''),
  batchOpen = ref(false),
  batchId = ref(''),
  recordsOpen = ref(false),
  recordKind = ref('drafts'),
  records = ref([]),
  recordsLoading = ref(false),
  recordsError = ref(''),
  recordsPage = ref(1),
  recordsTotal = ref(0)
const recordsLoader = useListLoader(recordsLoading)
async function showRecords(kind = 'drafts', page = 1) {
  recordKind.value = kind
  recordsPage.value = page
  records.value = []
  recordsOpen.value = true
  recordsError.value = ''
  try {
    const result = await recordsLoader.run(signal =>
      api(`/api/v1/onboarding/${kind}?limit=10&offset=${(page - 1) * 10}${kind === 'drafts' ? '&purpose=device' : ''}`, { signal })
    )
    recordsTotal.value = result.total || 0
    records.value = (result.items || [])
      .map(row => ({ ...row, _body: recordBody(row) }))
      .filter(row => kind !== 'drafts' || !String(row._body.step || '').startsWith('preparation:'))
  } catch (error) {
    if (!isAbort(error)) recordsError.value = error.message
  }
}
function recordBody(record) {
  try {
    return typeof record.body === 'string' ? JSON.parse(record.body) : record.body || {}
  } catch {
    return {}
  }
}
function resumeRecord(record) {
  if (recordsLoading.value) return
  recordsOpen.value = false
  if (recordKind.value === 'drafts') {
    onboardingDraftId.value = record.id
    onboarding.value = true
  } else {
    batchId.value = record.id
    batchOpen.value = true
  }
}
function startBatch() {
  batchId.value = ''
  batchOpen.value = true
  connectionDevice.value = ''
}
const tabs = { all: '全部', DIRECT: '独立设备', GATEWAY: '主设备', CHILD: '子设备', pending: '待登记' }
const deviceTab = ref('all')
const nowMs = ref(Date.now())
function maintenanceText(device) {
  return device.maintenanceUntil > nowMs.value
    ? '检修剩余 ' + Math.ceil((device.maintenanceUntil - nowMs.value) / 60000) + ' 分钟 ' + (device.maintenanceReason || '')
    : ''
}
const filters = reactive({ category: '', productId: '', status: '', q: '', runtime: '', tag: '' })
const viewMode = ref('table')
const selectedDeviceIds = ref([])
const selectedDeviceIdSet = computed(() => new Set(selectedDeviceIds.value))
const batchAction = ref('')
const batchSubmitting = computed(() => Boolean(batchAction.value))
const products = ref([])
const registry = ref([]),
  registryTotal = ref(0),
  registryPage = ref(1),
  registryPageSize = ref(10)
const unregistered = ref([]),
  unregisteredTotal = ref(0),
  unregisteredPage = ref(1),
  unregisteredPageSize = ref(10)
const pendingCount = ref(0)
watch(
  () => registry.value.some(row => row.device.maintenanceUntil > nowMs.value),
  (active, _, onCleanup) => {
    if (!active) return
    nowMs.value = Date.now()
    const timer = setInterval(() => {
      nowMs.value = Date.now()
    }, 30000)
    onCleanup(() => clearInterval(timer))
  }
)
// 分组、筛选、页码和每页条数在刷新或切换菜单后恢复。
usePageState('devices', {
  tab: deviceTab,
  view: viewMode,
  category: toRef(filters, 'category'),
  productId: toRef(filters, 'productId'),
  status: toRef(filters, 'status'),
  q: toRef(filters, 'q'),
  runtime: toRef(filters, 'runtime'),
  tag: toRef(filters, 'tag'),
  page: registryPage,
  pageSize: registryPageSize,
  pendingPage: unregisteredPage,
  pendingPageSize: unregisteredPageSize
})
const loading = ref(false),
  listError = ref(''),
  updatesAvailable = ref(false)
const dialog = ref(false),
  saving = ref(false)
const credentialDialog = ref(false),
  credential = ref({})
const filtered = computed(() =>
  Boolean(filters.category || filters.productId || filters.status || filters.q.trim() || filters.runtime || filters.tag.trim())
)
const pendingTab = computed(() => deviceTab.value === 'pending')
function onSelectionChange(rows) {
  selectedDeviceIds.value = (rows || []).map(row => row?.device?.id).filter(Boolean)
}
function toggleCardSelect(id, checked) {
  if (checked) {
    if (!selectedDeviceIds.value.includes(id)) selectedDeviceIds.value = [...selectedDeviceIds.value, id]
  } else {
    selectedDeviceIds.value = selectedDeviceIds.value.filter(item => item !== id)
  }
}
const batchActionLabels = {
  enable: { title: '批量启用设备', verb: '启用', type: 'info' },
  disable: { title: '批量停用设备', verb: '停用', type: 'warning' },
  maintenance: { title: '批量检修设置', verb: '设置检修', type: 'warning' },
  delete: { title: '批量删除设备', verb: '删除', type: 'warning' }
}
async function runBatchAction(action, options = {}) {
  const ids = [...selectedDeviceIds.value]
  if (!ids.length || batchSubmitting.value) return
  const meta = batchActionLabels[action]
  const minutes = action === 'maintenance' ? Number(options.maintenanceMinutes ?? 60) : 0
  const isClearMaintenance = action === 'maintenance' && minutes <= 0
  const verbText =
    action === 'maintenance' ? (isClearMaintenance ? '解除检修' : `设为检修模式（${minutes} 分钟）`) : meta.verb
  const extraWarn = action === 'delete' ? '删除后无法恢复，且已有活动告警的设备将被跳过。' : ''
  const ok = await confirmed(`确定对已选的 ${ids.length} 台设备执行“${verbText}”？${extraWarn}`, meta.title, {
    type: meta.type,
    confirmButtonText: `确定${action === 'maintenance' ? (isClearMaintenance ? '解除' : '检修') : meta.verb}`,
    cancelButtonText: '取消'
  })
  if (!ok) return
  batchAction.value = action
  try {
    const body = { action, deviceIds: ids }
    if (action === 'maintenance') {
      body.maintenanceMinutes = minutes
      body.maintenanceReason = isClearMaintenance ? '' : '现场检修'
    }
    const res = await api('/api/v1/device-registry/batch', {
      method: 'POST',
      body: JSON.stringify(body)
    })
    const succeeded = Number(res?.succeeded ?? 0)
    const failed = Number(res?.failed ?? 0)
    if (failed > 0) {
      const firstErr = res?.errors?.[0]?.error
      UiMessage.warning(`批量${verbText}完成：成功 ${succeeded} 台，失败 ${failed} 台${firstErr ? `（${firstErr}）` : ''}`)
    } else {
      UiMessage.success(`批量${verbText}成功，共 ${succeeded} 台设备`)
    }
    selectedDeviceIds.value = []
    await load({ catalog: false })
  } catch (error) {
    notifyError(error)
  } finally {
    batchAction.value = ''
  }
}
function handleBatchMaintenance(command) {
  const minutes = Number(command)
  if (!Number.isFinite(minutes) || minutes < 0) return
  void runBatchAction('maintenance', { maintenanceMinutes: minutes })
}

const productById = computed(() => new Map(products.value.map(item => [item.id, item])))
function categoryOf(productId) {
  return productById.value.get(productId)?.category || 'other'
}
function categoryIcon(productId) {
  const category = categoryOf(productId)
  if (category === 'smoke_detector' || category === 'smoke') return AlarmSmoke
  if (category === 'electrical_fire') return Zap
  if (category === 'fire') return Flame
  if (category === 'water_pressure') return Droplets
  if (category === 'gateway') return Router
  if (category === 'sensor') return Radio
  return Cpu
}
function productName(id) {
  return productById.value.get(id)?.name || id
}
function roleOf(device) {
  return device.deviceRole || 'DIRECT'
}
function relation(row) {
  const role = roleOf(row.device)
  if (role === 'GATEWAY') return `${row.childCount || 0} 个子设备`
  if (role === 'CHILD') return `所属主设备：${row.parent?.name || row.device.gatewayId || '不可查看'}`
  return '独立接入'
}

function registryQuery() {
  const query = new URLSearchParams({ page: String(registryPage.value), pageSize: String(registryPageSize.value) })
  if (deviceTab.value !== 'all') query.set('role', deviceTab.value)
  if (filters.category) query.set('category', filters.category)
  if (filters.productId) query.set('productId', filters.productId)
  if (filters.status) query.set('status', filters.status)
  if (filters.q.trim()) query.set('q', filters.q.trim())
  if (filters.runtime) query.set('runtime', filters.runtime)
  if (filters.tag.trim()) query.set('tag', filters.tag.trim())
  return query.toString()
}

let searchTimer = 0
const loader = useListLoader(loading)
const productsLoaded = ref(false)
const productsLoader = useListLoader()
async function loadProducts({ force = false } = {}) {
  if (productsLoaded.value && !force) return
  try {
    const productData = await productsLoader.run(signal => apiAll('/api/v1/products', { signal }))
    products.value = productData.items || []
    productsLoaded.value = true
  } catch (error) {
    if (!isAbort(error)) productsLoaded.value = false
  }
}
async function load({ catalog = true } = {}) {
  const pending = pendingTab.value
  updatesAvailable.value = false
  const productTask = catalog ? loadProducts({ force: true }) : null
  try {
    const [list, pendingData] = await loader.run(signal =>
      Promise.all([
        pending
          ? api(`/api/v1/devices?unregistered=true&page=${unregisteredPage.value}&pageSize=${unregisteredPageSize.value}`, { signal })
          : api(`/api/v1/device-registry?${registryQuery()}`, { signal }),
        pending ? null : api('/api/v1/devices?unregistered=true&page=1&pageSize=1', { signal })
      ])
    )
    listError.value = ''
    if (pending) {
      unregistered.value = list.items || []
      unregisteredTotal.value = pendingCount.value = Number(list.total ?? 0)
    } else {
      registry.value = list.items || []
      registryTotal.value = Number(list.total ?? list.count ?? 0)
      pendingCount.value = Number(pendingData?.total ?? pendingData?.count ?? 0)
      selectedDeviceIds.value = []
    }
  } catch (error) {
    // 失败只在列表上方显示一处可重试的错误。
    if (!isAbort(error)) listError.value = error?.status === 401 ? '' : errorMessage(error) || '读取设备失败'
  }
  if (productTask) await productTask
}
function changeFilter() {
  clearTimeout(searchTimer)
  registryPage.value = 1
  unregisteredPage.value = 1
  load({ catalog: false })
}
function search() {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(changeFilter, 300)
}
const { changePage: changeRegistryPage, changePageSize: changeRegistryPageSize } = usePagedList(
  () => load({ catalog: false }),
  { page: registryPage, pageSize: registryPageSize }
)
const { changePage: changeUnregisteredPage, changePageSize: changeUnregisteredPageSize } = usePagedList(
  () => load({ catalog: false }),
  { page: unregisteredPage, pageSize: unregisteredPageSize }
)

// 编辑设备；新设备统一通过“添加设备”向导创建。
const blank = () => ({
  id: '',
  name: '',
  productId: '',
  deviceRole: 'DIRECT',
  gatewayId: '',
  status: 'ENABLED',
  tags: [{ key: '', value: '' }],
  description: '',
  reportIntervalSec: null,
  offlineToleranceSec: null,
  maintenanceUntil: 0,
  maintenanceReason: ''
})
const form = reactive(blank())
const selectedGateway = ref(null)
const {
  devices: gateways,
  loading: gatewaysLoading,
  search: searchGateways,
  onSearch: onGatewaySearch,
  dispose: disposeGateways
} = useDeviceSearch(() => ({ id: form.gatewayId, name: selectedGateway.value?.id === form.gatewayId ? selectedGateway.value.name : '' }), {
  role: 'GATEWAY'
})
const formGuard = trackDialogForm(dialog, () => form)
async function closeEditor() {
  if (saving.value) return
  if (await confirmClose(formGuard.dirty())) dialog.value = false
}
watch(
  () => [dialog.value, form.deviceRole],
  ([openState, role]) => {
    if (openState && role === 'CHILD') void searchGateways('')
    else disposeGateways()
  },
  { flush: 'sync' }
)
function open(target) {
  const device = target?.device || target || {}
  const parent = target?.parent || null
  const tags = Object.entries(device.tags || {}).map(([key, value]) => ({ key, value }))
  Object.assign(form, blank(), {
    ...device,
    deviceRole: device.deviceRole || roleOf(device),
    tags: tags.length ? tags : [{ key: '', value: '' }]
  })
  const parentName = parent?.id === form.gatewayId ? parent?.name || '' : ''
  selectedGateway.value = form.gatewayId ? { id: form.gatewayId, name: parentName } : null
  gateways.value = form.gatewayId ? [{ id: form.gatewayId, name: parentName || form.gatewayId }] : []
  dialog.value = true
}
async function save() {
  if (saving.value || !form.id) return
  if (!form.name.trim() || !form.productId) return UiMessage.warning('请填写设备名称并选择设备模板')
  if (form.deviceRole === 'CHILD' && !form.gatewayId) return UiMessage.warning('请选择所属主设备')
  saving.value = true
  try {
    const tags = Object.fromEntries(form.tags.filter(row => row.key.trim()).map(row => [row.key.trim(), row.value]))
    const value = { ...form, tags }
    if (value.deviceRole !== 'CHILD') value.gatewayId = ''
    await api(`/api/v1/device-registry/${encodeURIComponent(value.id)}`, { method: 'PUT', body: JSON.stringify(value) })
    dialog.value = false
    UiMessage.success('设备已保存')
    await load({ catalog: false })
  } catch (error) {
    notifyError(error)
  } finally {
    saving.value = false
  }
}
// 登记进行中的待登记设备编号，避免重复点击重复登记。
const registering = ref('')
async function register(id) {
  if (registering.value) return
  registering.value = id
  try {
    const result = await api(`/api/v1/discovered-devices/${encodeURIComponent(id)}/register`, { method: 'POST', body: '{}' })
    if (result.credential) showCredential(result.credential)
    UiMessage.success('设备已登记，可在设备列表中查看')
    await load({ catalog: false })
  } catch (error) {
    notifyError(error)
  } finally {
    registering.value = ''
  }
}
function showCredential(value) {
  credential.value = value
  credentialDialog.value = true
}
async function copyCredential() {
  if (await copyText(`X-Device-Key: ${credential.value.accessKey}\nX-Device-Secret: ${credential.value.secret}`))
    UiMessage.success('凭证已复制')
  else UiMessage.warning('浏览器不允许复制，请手动选择文本')
}
function hasReported(row) {
  return Number(row.runtimeState?.lastSeenAt || 0) > 0
}
function displayBusinessStatus(row) {
  return row?.device?.status === 'DISABLED' ? 'OFFLINE' : row?.runtimeState?.businessStatus || 'NEVER_SEEN'
}
function openRaw(id) {
  emit('navigate', 'raw', { deviceId: id })
}
function removeDevice(row) {
  return confirmDelete({
    label: row.name || row.id,
    path: `/api/v1/device-registry/${encodeURIComponent(row.id)}`,
    onDeleted: () => load({ catalog: false })
  })
}
const togglingDeviceIds = reactive(new Set())
async function toggleDeviceStatus(row) {
  const id = row?.device?.id
  if (!id || togglingDeviceIds.has(id)) return
  const disabling = row.device.status !== 'DISABLED'
  const verb = disabling ? '停用' : '启用'
  const isGateway = roleOf(row.device) === 'GATEWAY'
  if (disabling) {
    const ok = await confirmed(
      `确定停用设备「${row.device.name || id}」？${isGateway ? '停用主设备后，其下属子设备也会同步显示为离线。' : '停用后设备将立即显示为离线。'}`,
      '停用设备',
      { type: 'warning', confirmButtonText: '确定停用', cancelButtonText: '取消' }
    )
    if (!ok) return
  }
  togglingDeviceIds.add(id)
  try {
    const res = await api('/api/v1/device-registry/batch', {
      method: 'POST',
      body: JSON.stringify({ action: disabling ? 'disable' : 'enable', deviceIds: [id] })
    })
    if (Number(res?.failed ?? 0) > 0) {
      UiMessage.error(res?.errors?.[0]?.error || `${verb}设备失败`)
    } else {
      UiMessage.success(`已${verb}设备「${row.device.name || id}」`)
    }
    await load({ catalog: false })
  } catch (error) {
    notifyError(error)
  } finally {
    togglingDeviceIds.delete(id)
  }
}
function rowActions(row) {
  const isDisabled = row.device.status === 'DISABLED'
  return [
    {
      key: 'detail',
      label: '详情',
      onClick: () => {
        connectionDevice.value = row.device.id
      }
    },
    {
      key: isDisabled ? 'enable' : 'disable',
      label: isDisabled ? '启用' : '停用',
      type: isDisabled ? 'primary' : 'warning',
      permission: 'PUT /api/v1/device-registry/:id',
      loading: togglingDeviceIds.has(row.device.id),
      disabled: togglingDeviceIds.has(row.device.id),
      onClick: () => toggleDeviceStatus(row)
    },
    { key: 'raw', label: '查看数据', permission: 'menu:raw', disabled: !hasReported(row), onClick: () => openRaw(row.device.id) }, // 未上报时禁用而不隐藏，各行操作位置保持一致。
    { key: 'edit', label: '编辑', permission: 'PUT /api/v1/device-registry/:id', onClick: () => open(row) },
    {
      key: 'delete',
      label: '删除',
      type: 'danger',
      permission: 'DELETE /api/v1/device-registry/:id',
      onClick: () => removeDevice(row.device)
    }
  ]
}
function startOnboarding() {
  connectionDevice.value = ''
  onboardingDraftId.value = ''
  onboarding.value = true
}
function leaveOnboarding(id = '') {
  onboarding.value = false
  batchOpen.value = false
  connectionDevice.value = id
  load()
}

// 设备每次上报都会刷新最后活跃时间：可见行就地更新时间，只有运行状态变化或出现新设备才提示刷新。
useRealtime(['deviceAdded', 'state'], ([event]) => realtime(event))
function realtime(event) {
  if (event.kind === 'deviceAdded') {
    updatesAvailable.value = true
    return
  }
  const state = event.data
  const id = event.deviceId
  if (!id) return
  if (event.added) {
    updatesAvailable.value = true
    return
  }
  const row = registry.value.find(item => item.device?.id === id)
  const pending = unregistered.value.find(item => item.deviceId === id)
  if (row) {
    if (!row.runtimeState || row.runtimeState.businessStatus !== state.businessStatus) updatesAvailable.value = true
    else row.runtimeState = { ...row.runtimeState, ...state }
  }
  if (pending) {
    if (['businessStatus', 'connectionStatus', 'dataStatus'].some(key => pending[key] !== state[key])) updatesAvailable.value = true
    else Object.assign(pending, state)
  }
  // 不在当前页的设备只在可能进入运行状态筛选结果时提示。
  if (!row && !pending && !pendingTab.value && filters.runtime && state.businessStatus === filters.runtime) updatesAvailable.value = true
}
onMounted(() => {
  const detail = takeNavigation()
  if (detail.onboarding) {
    onboarding.value = true
    onboardingProductId.value = detail.productId || ''
  } else if (detail.productId) {
    deviceTab.value = 'all'
    filters.productId = detail.productId
    registryPage.value = 1
  }
  if (detail.deviceId) connectionDevice.value = detail.deviceId
  load()
})
onBeforeUnmount(() => {
  clearTimeout(searchTimer)
  disposeGateways()
})
</script>

<template>
  <DeviceBatchOnboarding v-if="batchOpen" :key="batchId" :batch-id="batchId" @close="leaveOnboarding()" @detail="leaveOnboarding" />
  <DeviceOnboarding
    v-else-if="onboarding"
    :key="onboardingDraftId"
    :draft-id="onboardingDraftId"
    :initial-product-id="onboardingProductId"
    @close="leaveOnboarding()"
    @done="leaveOnboarding()"
    @detail="leaveOnboarding"
    @navigate="(page, query) => emit('navigate', page, query)"
  />
  <template v-else>
    <DeviceConnection
      v-if="connectionDevice"
      :key="connectionDevice"
      :device-id="connectionDevice"
      @device="id => (connectionDevice = id)"
      @close="connectionDevice = ''"
      @navigate="
        (page, query) => {
          connectionDevice = ''
          emit('navigate', page, query)
        }
      "
    />
    <section class="filter-panel devices-filter-panel" aria-label="设备筛选与操作">
      <div class="filter-panel__row">
        <div class="filter-panel__group">
          <ui-radio-group v-model="deviceTab" class="segmented-choice-group" aria-label="设备分组" @change="changeFilter">
            <ui-radio-button v-for="(text, key) in tabs" :key="key" :value="key"
              >{{ text }}<template v-if="key === 'pending' && pendingCount"> · {{ pendingCount }}</template></ui-radio-button
            >
          </ui-radio-group>
          <span v-if="updatesAvailable" class="devices-update-hint" role="status">有新数据，点击“刷新”查看</span>
        </div>
        <div class="filter-panel__actions">
          <ui-radio-group v-if="!pendingTab" v-model="viewMode" class="segmented-choice-group" size="small" aria-label="视图切换">
            <ui-radio-button value="cards"><span class="view-toggle-item"><LayoutGrid />卡片</span></ui-radio-button>
            <ui-radio-button value="table"><span class="view-toggle-item"><List />列表</span></ui-radio-button>
          </ui-radio-group>
          <span v-if="!pendingTab" class="toolbar-divider" aria-hidden="true" />
          <ui-button :loading="loading" @click="load()"><RefreshCw />刷新</ui-button>
          <ui-dropdown
            v-permission="'POST /api/v1/device-registry'"
            trigger="click"
            @command="cmd => showRecords(cmd)"
          >
            <ui-button>接入记录<ChevronDown /></ui-button>
            <template #dropdown>
              <ui-dropdown-menu>
                <ui-dropdown-item command="drafts">接入草稿</ui-dropdown-item>
                <ui-dropdown-item command="batches">批量记录</ui-dropdown-item>
              </ui-dropdown-menu>
            </template>
          </ui-dropdown>
          <ui-button v-permission="'POST /api/v1/device-registry'" @click="startBatch">批量添加</ui-button>
          <ui-button v-permission="'POST /api/v1/device-registry'" type="primary" @click="startOnboarding"><Plus />添加设备</ui-button>
        </div>
      </div>
      <div v-if="!pendingTab" class="filter-panel__row filter-panel__row--divider devices-filter-grid">
        <ui-input
          v-model="filters.q"
          clearable
          maxlength="128"
          placeholder="设备名称或编号"
          aria-label="搜索设备"
          @input="search"
          @keyup.enter="changeFilter"
          ><template #prefix><Search /></template
        ></ui-input>
        <ui-select
          v-model="filters.productId"
          clearable
          filterable
          placeholder="全部设备模板"
          aria-label="所属设备模板"
          @change="changeFilter"
        >
          <ui-option v-for="item in products" :key="item.id" :value="item.id" :label="item.name || item.id" />
        </ui-select>
        <ui-select
          v-model="filters.category"
          clearable
          placeholder="全部设备类型"
          aria-label="设备类型"
          @change="changeFilter"
        >
          <ui-option v-for="(text, key) in categories" :key="key" :value="key" :label="text" />
        </ui-select>
        <ui-select
          v-model="filters.runtime"
          clearable
          placeholder="全部运行状态"
          aria-label="运行状态"
          @change="changeFilter"
        >
          <ui-option v-for="(text, key) in businessStatuses" :key="key" :value="key" :label="text" />
        </ui-select>
        <ui-select
          v-model="filters.status"
          clearable
          placeholder="全部启用状态"
          aria-label="启用状态"
          @change="changeFilter"
        >
          <ui-option v-for="(text, key) in enabledStatuses" :key="key" :value="key" :label="text" />
        </ui-select>
        <ui-input
          v-model="filters.tag"
          clearable
          maxlength="64"
          placeholder="标签筛选"
          aria-label="按标签筛选"
          @input="search"
          @keyup.enter="changeFilter"
        />
      </div>
    </section>

    <ui-dialog v-model="recordsOpen" :title="recordKind === 'drafts' ? '继续设备接入' : '批量登记记录'" width="min(780px,94vw)">
      <ui-alert v-if="recordsError" :title="recordsError" type="error" :closable="false" /><ui-button
        v-if="recordsError"
        @click="showRecords(recordKind)"
        >重试</ui-button
      >
      <ui-table :data="records" :loading="recordsLoading" empty-text="暂无记录"
        ><ui-table-column label="设备 / 模板"
          ><template #default="{ row }">{{
            row._body.request?.device?.name ||
            row._body.request?.newProduct?.name ||
            productName(row.productId || row._body.productId) ||
            row.id
          }}</template></ui-table-column
        ><ui-table-column label="状态"
          ><template #default="{ row }">{{
            recordKind === 'drafts'
              ? { template: '选择模板', connection: '设备与连接', verify: '现场验证' }[row._body.step] || '草稿'
              : { PENDING: '待处理', RUNNING: '登记中', COMPLETED: '已登记', PARTIAL: '部分失败', FAILED: '登记失败' }[row.status] ||
                row.status
          }}</template></ui-table-column
        ><ui-table-column label="更新时间"
          ><template #default="{ row }">{{ formatTime(row.updatedAt) }}</template></ui-table-column
        ><ui-table-column label="操作"
          ><template #default="{ row }"><ui-button size="small" @click="resumeRecord(row)">继续查看</ui-button></template></ui-table-column
        ></ui-table
      >
      <ui-pagination
        v-if="recordsTotal > 10"
        :current-page="recordsPage"
        :page-size="10"
        :total="recordsTotal"
        layout="prev,pager,next"
        @current-change="page => showRecords(recordKind, page)"
      />
    </ui-dialog>

    <DataTableCard
      v-if="!pendingTab"
      :title="`${tabs[deviceTab]} · ${registryTotal} 台`"
      :page="registryPage"
      :page-size="registryPageSize"
      :total="registryTotal"
      :error="listError"
      @retry="load()"
      @update:page="changeRegistryPage"
      @update:page-size="changeRegistryPageSize"
    >
      <div v-if="selectedDeviceIds.length > 0" class="device-batch-bar" role="region" aria-label="批量操作栏">
        <span class="device-batch-bar__count">已选 <strong>{{ selectedDeviceIds.length }}</strong> 台设备</span>
        <div class="device-batch-bar__actions">
          <ui-button
            v-if="can('PUT /api/v1/device-registry/:id')"
            size="small"
            :loading="batchAction === 'enable'"
            :disabled="batchSubmitting && batchAction !== 'enable'"
            @click="runBatchAction('enable')"
            >批量启用</ui-button
          >
          <ui-button
            v-if="can('PUT /api/v1/device-registry/:id')"
            size="small"
            :loading="batchAction === 'disable'"
            :disabled="batchSubmitting && batchAction !== 'disable'"
            @click="runBatchAction('disable')"
            >批量停用</ui-button
          >
          <ui-dropdown v-if="can('PUT /api/v1/device-registry/:id')" trigger="click" @command="handleBatchMaintenance">
            <ui-button size="small" :loading="batchAction === 'maintenance'" :disabled="batchSubmitting && batchAction !== 'maintenance'"
              >批量检修<ChevronDown
            /></ui-button>
            <template #dropdown>
              <ui-dropdown-menu>
                <ui-dropdown-item command="60">进入检修（60 分钟）</ui-dropdown-item>
                <ui-dropdown-item command="180">进入检修（180 分钟）</ui-dropdown-item>
                <ui-dropdown-item command="0">解除检修（0 分钟）</ui-dropdown-item>
              </ui-dropdown-menu>
            </template>
          </ui-dropdown>
          <ui-button
            v-if="can('DELETE /api/v1/device-registry/:id')"
            size="small"
            type="danger"
            :loading="batchAction === 'delete'"
            :disabled="batchSubmitting && batchAction !== 'delete'"
            @click="runBatchAction('delete')"
            >批量删除</ui-button
          >
          <ui-button size="small" :disabled="batchSubmitting" @click="selectedDeviceIds = []">取消选择</ui-button>
        </div>
      </div>

      <div v-if="viewMode === 'cards'" class="device-cards-wrap" :class="{ 'ui-loading': loading }">
        <ui-empty
          v-if="!registry.length && !loading"
          :description="filtered ? '没有符合筛选条件的设备' : '暂无设备，点击“添加设备”开始'"
        />
        <div v-else class="resource-card-grid">
          <article
            v-for="row in registry"
            :key="row.device.id"
            class="jet-device-card"
            :class="{
              'is-selected': selectedDeviceIdSet.has(row.device.id),
              'is-disabled': row.device.status === 'DISABLED'
            }"
          >
            <header class="jet-device-card__head">
              <ui-checkbox
                :model-value="selectedDeviceIdSet.has(row.device.id)"
                :aria-label="`选择设备 ${row.device.name}`"
                @update:model-value="checked => toggleCardSelect(row.device.id, checked)"
              />
              <component :is="categoryIcon(row.device.productId)" class="jet-device-card__icon" aria-hidden="true" />
              <button type="button" class="jet-device-card__title" @click="connectionDevice = row.device.id">
                <strong :title="row.device.name">{{ row.device.name }}</strong>
                <small :title="row.device.id">{{ row.device.id }}</small>
              </button>
              <StatusDot
                :tone="tone(businessStatusTones, displayBusinessStatus(row))"
                :label="label(businessStatuses, displayBusinessStatus(row))"
              />
            </header>
            <dl class="jet-device-card__meta">
              <dt>设备模板</dt>
              <dd class="jet-device-card__product" :title="productName(row.device.productId)">{{ productName(row.device.productId) }}</dd>
              <dt>设备类型</dt>
              <dd>
                {{ label(categories, categoryOf(row.device.productId)) }} · {{ label(deviceRoles, roleOf(row.device), '独立设备') }}
                <ui-tag v-if="row.device.status === 'DISABLED'" size="small" type="warning">已停用</ui-tag>
              </dd>
              <dt>最后活跃</dt>
              <dd>{{ formatTime(row.runtimeState?.lastSeenAt) }}</dd>
              <template v-if="maintenanceText(row.device)">
                <dt>检修状态</dt>
                <dd class="jet-device-card__maint">{{ maintenanceText(row.device) }}</dd>
              </template>
            </dl>
            <footer class="jet-device-card__actions">
              <RowActions bar :actions="rowActions(row)" />
            </footer>
          </article>
        </div>
      </div>

      <template v-else>
        <div class="only-desktop">
          <ui-table
            v-loading="loading"
            :data="registry"
            :row-key="row => row.device.id"
            :checked-row-keys="selectedDeviceIds"
            :empty-text="filtered ? '没有符合筛选条件的设备' : '暂无设备，点击“添加设备”开始'"
            @selection-change="onSelectionChange"
          >
            <ui-table-column type="selection" width="44" />
            <ui-table-column label="设备" min-width="200"
              ><template #default="{ row }"
                ><button type="button" class="device-name" @click="connectionDevice = row.device.id">{{ row.device.name }}</button
                ><small class="subline">{{ row.device.id }}</small
                ><small class="subline">{{ maintenanceText(row.device) }}</small></template
              ></ui-table-column
            >
            <ui-table-column label="设备模板" min-width="160"
              ><template #default="{ row }">{{ productName(row.device.productId) }}</template></ui-table-column
            >
            <ui-table-column label="设备类型" min-width="128"
              ><template #default="{ row }">{{ label(categories, categoryOf(row.device.productId)) }}</template></ui-table-column
            >
            <ui-table-column label="运行状态" width="124"
              ><template #default="{ row }"
                ><StatusDot
                  :tone="tone(businessStatusTones, displayBusinessStatus(row))"
                  :label="label(businessStatuses, displayBusinessStatus(row))" /></template
            ></ui-table-column>
            <ui-table-column label="启用" width="104"
              ><template #default="{ row }"
                ><StatusDot
                  :tone="tone(enabledStatusTones, row.device.status)"
                  :label="label(enabledStatuses, row.device.status)" /></template
            ></ui-table-column>
            <ui-table-column v-if="deviceTab !== 'DIRECT'" label="所属关系" min-width="170"
              ><template #default="{ row }"
                >{{ relation(row) }}<small v-if="row.device.autoRegistered" class="subline">由协议自动登记</small></template
              ></ui-table-column
            >
            <ui-table-column label="最后活跃" min-width="160"
              ><template #default="{ row }">{{ formatTime(row.runtimeState?.lastSeenAt) }}</template></ui-table-column
            >
            <ui-table-column label="操作" fixed="right" width="220" align="right"
              ><template #default="{ row }"><RowActions :actions="rowActions(row)" /></template
            ></ui-table-column>
          </ui-table>
        </div>
        <ul class="device-cards only-mobile" :class="{ 'ui-loading': loading }">
          <li
            v-for="row in registry"
            :key="row.device.id"
            class="device-card"
            :class="{ 'is-selected': selectedDeviceIdSet.has(row.device.id) }"
          >
            <div class="device-card__head">
              <ui-checkbox
                :model-value="selectedDeviceIdSet.has(row.device.id)"
                :aria-label="`选择设备 ${row.device.name}`"
                @update:model-value="checked => toggleCardSelect(row.device.id, checked)"
              />
              <button type="button" class="device-card__title" @click="connectionDevice = row.device.id">
                <strong>{{ row.device.name }}</strong
                ><small>{{ row.device.id }}</small
                ><small>{{ maintenanceText(row.device) }}</small>
              </button>
            </div>
            <div class="device-card__meta">
              <StatusDot
                :tone="tone(businessStatusTones, displayBusinessStatus(row))"
                :label="label(businessStatuses, displayBusinessStatus(row))"
              />
              <span>{{ productName(row.device.productId) }}</span>
              <span v-if="roleOf(row.device) !== 'DIRECT'">{{ relation(row) }}</span>
              <span>最后活跃 {{ formatTime(row.runtimeState?.lastSeenAt) }}</span>
            </div>
            <RowActions :actions="rowActions(row)" />
          </li>
          <li v-if="!registry.length && !loading" class="device-cards__empty">
            {{ filtered ? '没有符合筛选条件的设备' : '暂无设备，点击“添加设备”开始' }}
          </li>
        </ul>
      </template>
    </DataTableCard>

    <DataTableCard
      v-else
      :title="`平台已收到数据、尚未登记的设备 · ${unregisteredTotal} 台`"
      :page="unregisteredPage"
      :page-size="unregisteredPageSize"
      :total="unregisteredTotal"
      :error="listError"
      @retry="load()"
      @update:page="changeUnregisteredPage"
      @update:page-size="changeUnregisteredPageSize"
    >
      <ui-table v-loading="loading" :data="unregistered" empty-text="当前没有待登记的设备">
        <ui-table-column prop="deviceId" label="设备编号" min-width="190" />
        <ui-table-column label="设备模板" min-width="150"
          ><template #default="{ row }">{{ productName(row.productId) }}</template></ui-table-column
        >
        <ui-table-column label="运行状态" width="110"
          ><template #default="{ row }"
            ><StatusDot
              :tone="tone(businessStatusTones, row.businessStatus)"
              :label="label(businessStatuses, row.businessStatus)" /></template
        ></ui-table-column>
        <ui-table-column label="连接状态" width="100"
          ><template #default="{ row }">{{ label(connectionStatuses, row.connectionStatus) }}</template></ui-table-column
        >
        <ui-table-column label="数据状态" width="100"
          ><template #default="{ row }">{{ label(dataStatuses, row.dataStatus) }}</template></ui-table-column
        >
        <ui-table-column label="最后活跃" min-width="160"
          ><template #default="{ row }">{{ formatTime(row.lastSeenAt) }}</template></ui-table-column
        >
        <ui-table-column label="操作" fixed="right" width="130" align="right"
          ><template #default="{ row }"
            ><RowActions
              :actions="[
                {
                  key: 'register',
                  label: '一键登记',
                  permission: 'POST /api/v1/discovered-devices/:id/register',
                  loading: registering === row.deviceId,
                  disabled: Boolean(registering),
                  onClick: () => register(row.deviceId)
                }
              ]"
          /></template
          ></ui-table-column
        >
      </ui-table>
    </DataTableCard>

    <DeviceEditDialog
      :visible="dialog"
      :saving="saving"
      :form="form"
      :product-name="productName"
      :device-roles="deviceRoles"
      :gateways="gateways"
      :gateways-loading="gatewaysLoading"
      @close="closeEditor"
      @save="save"
      @gateway-search="onGatewaySearch"
    />

    <DeviceCredentialDialog v-model="credentialDialog" :credential="credential" @closed="credential = {}" @copy="copyCredential" />
  </template>
</template>

<style scoped>
.devices-update-hint {
  color: var(--info-text);
  font-size: var(--font-size-sm);
}
.devices-filter-panel {
  container-type: inline-size;
}
.devices-filter-grid {
  display: grid;
  grid-template-columns: minmax(180px, 1.3fr) repeat(4, minmax(120px, 1fr)) minmax(120px, 0.9fr);
  gap: var(--space-2);
}
.devices-filter-grid > * {
  width: 100%;
  min-width: 0;
}
.device-batch-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2) var(--space-4);
  padding: var(--space-2) var(--space-4);
  background: var(--primary-soft);
  border-bottom: 1px solid var(--primary-border);
  font-size: var(--font-size-sm);
  color: var(--primary-text);
}
.device-batch-bar__count strong {
  font-weight: var(--font-weight-semibold);
}
.device-batch-bar__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}
.device-cards-wrap {
  padding: var(--space-4);
  min-height: 180px;
}
.device-cards-wrap .resource-card-grid {
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 300px), 1fr));
}
.jet-device-card {
  display: flex;
  flex-direction: column;
  min-width: 0;
  background: var(--surface);
  border: 2px solid var(--border-strong);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-xs);
  transition:
    border-color 0.16s ease,
    box-shadow 0.16s ease;
}
.jet-device-card.is-disabled {
  border-left-color: var(--warning);
}
.jet-device-card:hover {
  border-color: var(--primary-hover);
  box-shadow: var(--shadow-sm);
}
.jet-device-card.is-selected {
  border-color: var(--primary);
  background: var(--primary-soft);
}
.jet-device-card__head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-4) var(--space-4) 0;
}
.jet-device-card__icon {
  flex: none;
  width: 42px;
  height: 42px;
  padding: var(--space-2);
  border-radius: var(--radius-md);
  background: var(--primary-soft);
  color: var(--primary-text);
}
.jet-device-card__title {
  flex: 1;
  min-width: 0;
  text-align: left;
  cursor: pointer;
}
.jet-device-card__title strong,
.jet-device-card__title small,
.jet-device-card__product {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.jet-device-card__title strong {
  color: var(--text-strong);
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
}
.jet-device-card__title:hover strong {
  color: var(--primary-text);
  text-decoration: underline;
}
.jet-device-card__title small {
  color: var(--text-muted);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
}
.jet-device-card__meta {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  align-items: baseline;
  gap: 6px var(--space-4);
  padding: var(--space-3) var(--space-4) var(--space-4);
  overflow-wrap: anywhere;
}
.jet-device-card__meta dt {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
.jet-device-card__maint {
  color: var(--warning-text);
}
.jet-device-card__actions {
  margin-top: auto;
  border-top: 1px solid var(--border-strong);
  background: var(--surface-muted);
  border-radius: 0 0 var(--radius-md) var(--radius-md);
  overflow: hidden;
}
.device-name {
  padding: 0;
  color: var(--text-strong);
  background: none;
  border: 0;
  font: inherit;
  font-weight: var(--font-weight-semibold);
  text-align: left;
  cursor: pointer;
}
.device-name:hover {
  color: var(--primary-text);
  text-decoration: underline;
}
.device-cards {
  position: relative;
  margin: 0;
  padding: 0;
  list-style: none;
}
.device-card {
  display: grid;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--border);
}
.device-card.is-selected {
  background: var(--primary-soft);
}
.device-card:last-child {
  border-bottom: 0;
}
.device-card__head {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
}
.device-card__title {
  display: grid;
  flex: 1;
  min-width: 0;
  gap: 2px;
  padding: 0;
  color: var(--text-strong);
  background: none;
  border: 0;
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.device-card__title strong {
  font-size: var(--font-size-lg);
  overflow-wrap: anywhere;
  font-weight: var(--font-weight-semibold);
}
.device-card__title:hover strong {
  color: var(--primary-text);
  text-decoration: underline;
}
.device-card__title small {
  color: var(--text-muted);
  font-size: var(--font-size-xs);
  overflow-wrap: anywhere;
}
.device-card__meta {
  overflow-wrap: anywhere;
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-3);
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
}
.device-card :deep(.row-actions) {
  justify-content: flex-start;
}
.device-cards__empty {
  padding: var(--space-8) var(--space-4);
  color: var(--text-muted);
  text-align: center;
}
@media (max-width: 767px) {
  .filter-panel__group :deep(.segmented-choice-group) {
    display: flex;
    flex-wrap: wrap;
  }
  .device-cards-wrap {
    padding: var(--space-2);
  }
}
@media (max-width: 359px) {
  .jet-device-card__icon {
    display: none;
  }
}
@container (max-width: 920px) {
  .devices-filter-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
@container (max-width: 460px) {
  .filter-panel__group :deep(.ui-radio-button) {
    flex: 1 1 26%;
  }
  .devices-filter-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
@container (max-width: 288px) {
  .devices-filter-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
