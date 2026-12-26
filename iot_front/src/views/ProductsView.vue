<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { takeNavigation } from '../router/paths'
import { errorMessage, transportLabel, formatLabel } from '../presentation'
import { useListLoader } from '../composables/useListLoader'
import { usePagedList } from '../composables/usePagedList'
import { usePageState } from '../composables/usePageState.js'
import { confirmClose, trackDialogForm } from '../composables/unsavedGuard.js'
import { api, isAbort, notifyError } from '../api'
import { createClientId } from '../clientId'
import { confirmDelete, confirmed } from '../deleteAction'
import { categories, enabledStatuses, enabledStatusTones, label, tone } from '../labels'
import { can } from '../permissions'
import { UiMessage } from '../ui/feedback'
import { LayoutGrid, List, Plus, RefreshCw, RotateCcw, Search } from '@lucide/vue'
import DataTableCard from '../components/layout/DataTableCard.vue'
import FilterBar from '../components/layout/FilterBar.vue'
import RowActions from '../components/layout/RowActions.vue'
import StatusDot from '../components/layout/StatusDot.vue'
import ThingModelEditor from '../components/ThingModelEditor.vue'

const emit = defineEmits(['navigate'])

const products = ref([])
const protocolReleases = ref([])
const loading = ref(false)
const productPage = ref(1)
const productPageSize = ref(10)
const productTotal = ref(0)
const selectedProductIds = ref([])
const selectedProductIdSet = computed(() => new Set(selectedProductIds.value))
const batchAction = ref('')
const togglingProductId = ref('')
const batchSubmitting = computed(() => Boolean(batchAction.value))
const loadError = ref('')
const keyword = ref('')
const viewMode = ref('cards')

usePageState('products', { page: productPage, pageSize: productPageSize, q: keyword, view: viewMode })

let searchTimer = 0
const loader = useListLoader(loading)
async function load({ catalog = true } = {}) {
  try {
    const params = new URLSearchParams({
      page: String(productPage.value),
      pageSize: String(productPageSize.value)
    })
    if (keyword.value.trim()) params.set('q', keyword.value.trim())
    const [p, v2] = await loader.run(signal =>
      Promise.all([
        api(`/api/v1/products?${params.toString()}`, { signal }),
        catalog ? api('/api/v2/protocols', { signal }) : null
      ])
    )
    if (v2) {
      protocolReleases.value = (v2.items || []).flatMap(item =>
        (item.releases || [])
          .filter(r => r.status === 'PUBLISHED')
          .map(r => ({
            key: `${item.definition.id}@${r.version}`,
            protocolId: item.definition.id,
            version: r.version,
            name: `${item.definition.name} · ${r.version}`,
            transport: r.transport,
            payloadFormat: r.payloadFormat,
            artifact: r.artifact || {}
          }))
      )
    }
    products.value = p.items || []
    productTotal.value = Number(p.total ?? products.value.length)
    const visibleIds = new Set(products.value.map(item => item.id))
    selectedProductIds.value = selectedProductIds.value.filter(id => visibleIds.has(id))
    loadError.value = ''
  } catch (error) {
    if (!isAbort(error)) loadError.value = error?.status === 401 ? '' : errorMessage(error) || '产品列表读取失败'
  }
}

const { changePage, changePageSize } = usePagedList(() => load({ catalog: false }), {
  page: productPage,
  pageSize: productPageSize
})
function applySearch() {
  clearTimeout(searchTimer)
  productPage.value = 1
  load({ catalog: false })
}
function onSearchInput() {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(applySearch, 300)
}
function toggleCardSelect(id, checked) {
  if (checked) {
    if (!selectedProductIds.value.includes(id)) selectedProductIds.value = [...selectedProductIds.value, id]
  } else {
    selectedProductIds.value = selectedProductIds.value.filter(item => item !== id)
  }
}
function onTableSelectionChange(rows) {
  selectedProductIds.value = (rows || []).map(row => row.id).filter(Boolean)
}
const allCurrentSelected = computed(
  () => products.value.length > 0 && products.value.every(item => selectedProductIdSet.value.has(item.id))
)
function toggleSelectAllCurrent(checked) {
  selectedProductIds.value = checked ? products.value.map(item => item.id) : []
}
const batchActionLabels = {
  enable: { title: '批量启用设备模板', verb: '启用', type: 'info' },
  disable: { title: '批量停用设备模板', verb: '停用', type: 'warning' },
  delete: { title: '批量删除设备模板', verb: '删除', type: 'warning' }
}
const disableConfirmOpen = ref(false)
const disableConfirmLoading = ref(false)
const disableConfirm = reactive({
  mode: 'batch', // 'batch' | 'single'
  productIds: [],
  total: 0,
  devices: []
})

async function fetchAffectedDevices(productIds) {
  const devices = []
  let total = 0
  const seen = new Set()
  const results = await Promise.all(
    productIds.map(pid =>
      api(`/api/v1/device-registry?productId=${encodeURIComponent(pid)}&status=ENABLED&page=1&pageSize=100`).catch(() => ({
        items: [],
        total: 0
      }))
    )
  )
  for (const res of results) {
    total += Number(res.total || (res.items || []).length)
    for (const row of res.items || []) {
      const dev = row.device || row
      if (!dev?.id || seen.has(dev.id)) continue
      seen.add(dev.id)
      devices.push({
        id: dev.id,
        name: dev.name || dev.id,
        status: dev.status || 'ENABLED'
      })
    }
  }
  return { total, devices }
}

async function executeBatchAction(action, ids) {
  const meta = batchActionLabels[action]
  batchAction.value = action
  try {
    const res = await api('/api/v1/products/batch', {
      method: 'POST',
      body: JSON.stringify({ action, productIds: ids })
    })
    const okCount = Number(res.succeeded || 0)
    const failCount = Number(res.failed || 0)
    const disCount = Number(res.disabledDevices || 0)
    const extra = action === 'disable' && disCount > 0 ? `（同步停用 ${disCount} 台关联设备）` : ''
    if (failCount === 0) {
      UiMessage.success(`已${meta.verb} ${okCount} 个设备模板${extra}`)
    } else if (okCount === 0) {
      UiMessage.error(`全部失败（${failCount} 个）：${res.errors?.[0]?.error || '请检查权限与关联状态'}`)
    } else {
      UiMessage.warning(`成功 ${okCount} 个${extra}，跳过/失败 ${failCount} 个`)
    }
    selectedProductIds.value = []
    await load({ catalog: false })
  } catch (error) {
    notifyError(error)
  } finally {
    batchAction.value = ''
  }
}

async function runBatchAction(action) {
  const ids = [...selectedProductIds.value]
  if (!ids.length || batchSubmitting.value) return
  if (action === 'disable') {
    batchAction.value = 'disable'
    let affected
    try {
      affected = await fetchAffectedDevices(ids)
    } finally {
      batchAction.value = ''
    }
    if (affected.total > 0) {
      disableConfirm.mode = 'batch'
      disableConfirm.productIds = ids
      disableConfirm.total = affected.total
      disableConfirm.devices = affected.devices
      disableConfirmOpen.value = true
      return
    }
    const allAlreadyDisabled = ids.every(id => products.value.find(p => p.id === id)?.status === 'DISABLED')
    if (allAlreadyDisabled) {
      UiMessage.info('所选设备模板及关联设备均已处于停用状态')
      selectedProductIds.value = []
      return
    }
  }
  const meta = batchActionLabels[action]
  const extraWarn = action === 'delete' ? '删除后无法恢复，仍关联设备的模板将被跳过。' : ''
  const ok = await confirmed(`确定对已选的 ${ids.length} 个设备模板执行“${meta.verb}”？${extraWarn}`, meta.title, {
    type: meta.type,
    confirmButtonText: `确定${meta.verb}`,
    cancelButtonText: '取消'
  })
  if (!ok) return
  await executeBatchAction(action, ids)
}

async function confirmDisableWithDevices() {
  if (disableConfirmLoading.value) return
  disableConfirmLoading.value = true
  try {
    if (disableConfirm.mode === 'batch') {
      await executeBatchAction('disable', [...disableConfirm.productIds])
    } else {
      await submitSaveProduct()
    }
    disableConfirmOpen.value = false
  } finally {
    disableConfirmLoading.value = false
  }
}
onBeforeUnmount(() => clearTimeout(searchTimer))

// 方案 A 精简产品编辑弹窗：基本信息 + 绑定协议包（自动继承物模型/品类/故障码）+ TCP/UDP 监听端口
const editorOpen = ref(false)
const saving = ref(false)
const rollingBack = ref(false)
const isEditing = ref(false)
const originalStatus = ref('ENABLED')
const currentBinding = ref(null)
const selectedReleaseKey = ref('iot-standard@1.0.0')

const form = reactive({
  id: '',
  name: '',
  category: 'smoke_detector',
  transport: 'MQTT',
  payloadFormat: 'json',
  status: 'ENABLED',
  description: '',
  reportIntervalSec: null,
  offlineToleranceSec: null,
  offlineAlarmEnabled: false,
  offlineAlarmLevel: 'MEDIUM',
  thingModel: { properties: [], events: [], commands: [] },
  metadata: {},
  listener: {
    enabled: false,
    network: 'tcp',
    host: '0.0.0.0',
    port: 26875,
    idleTimeoutSec: 30
  }
})

const editorGuard = trackDialogForm(editorOpen, () => ({ form, selectedReleaseKey: selectedReleaseKey.value }))
async function closeEditor() {
  if (saving.value || rollingBack.value) return
  if (await confirmClose(editorGuard.dirty())) editorOpen.value = false
}

const selectedRelease = computed(() => protocolReleases.value.find(r => r.key === selectedReleaseKey.value) || null)
const needsListener = computed(() =>
  ['TCP', 'UDP', 'TCP_UDP'].includes(String(selectedRelease.value?.transport || form.transport).toUpperCase())
)

const impactLoading = ref(false)
const bindingImpact = ref(null)

async function loadBindingImpact(key) {
  bindingImpact.value = null
  if (!isEditing.value || !form.id || !key) return
  if (currentBinding.value && key === `${currentBinding.value.protocolId}@${currentBinding.value.version}`) return
  const at = key.lastIndexOf('@')
  if (at <= 0) return
  const protocolId = key.slice(0, at)
  const version = key.slice(at + 1)
  impactLoading.value = true
  try {
    bindingImpact.value = await api(
      `/api/v2/products/${encodeURIComponent(form.id)}/protocol-binding/impact?protocolId=${encodeURIComponent(protocolId)}&version=${encodeURIComponent(version)}`
    )
  } catch {
    bindingImpact.value = null
  } finally {
    impactLoading.value = false
  }
}

function onReleaseChange(key) {
  const rel = protocolReleases.value.find(r => r.key === key)
  if (!rel) return
  form.transport = rel.transport === 'MQTT_HTTP' ? 'MQTT' : rel.transport === 'TCP_UDP' ? 'TCP' : rel.transport
  form.payloadFormat = rel.payloadFormat || 'json'
  if (rel.artifact?.deviceCategory) {
    form.category = rel.artifact.deviceCategory
  }
  if (Array.isArray(rel.artifact?.properties) && rel.artifact.properties.length) {
    form.thingModel = {
      ...(form.thingModel || {}),
      properties: rel.artifact.properties.map(p => ({
        identifier: p.code,
        name: p.name || p.code,
        dataType: p.type || 'number',
        unit: p.unit || '',
        min: p.min,
        max: p.max
      }))
    }
  }
  if (rel.artifact?.faultCodes) {
    form.metadata = { ...(form.metadata || {}), faultCodes: rel.artifact.faultCodes }
  }
  if (['TCP', 'UDP', 'TCP_UDP'].includes(String(rel.transport).toUpperCase())) {
    form.listener.network = rel.transport === 'UDP' ? 'udp' : 'tcp'
  }
  loadBindingImpact(key)
}

function resetForm(product = null) {
  const base = product ? JSON.parse(JSON.stringify(product)) : {}
  form.id = base.id || `product_${createClientId().replaceAll('-', '').slice(0, 12)}`
  form.updatedAt = base.updatedAt
  form.name = base.name || ''
  form.category = base.category || 'smoke_detector'
  form.transport = base.transport || 'MQTT'
  form.payloadFormat = base.payloadFormat || 'json'
  form.status = base.status || 'ENABLED'
  form.description = base.description || ''
  form.reportIntervalSec = base.reportIntervalSec || null
  form.offlineToleranceSec = base.offlineToleranceSec || null
  form.offlineAlarmEnabled = Boolean(base.offlineAlarmEnabled)
  form.offlineAlarmLevel = base.offlineAlarmLevel || 'MEDIUM'
  form.thingModel = base.thingModel || { properties: [], events: [], commands: [] }
  form.metadata = base.metadata || {}
  form.listener = {
    enabled: Boolean(base.listener?.enabled),
    network: base.listener?.network || (String(form.transport).toUpperCase() === 'UDP' ? 'udp' : 'tcp'),
    host: base.listener?.host || '0.0.0.0',
    port: base.listener?.port || 26875,
    idleTimeoutSec: base.listener?.idleTimeoutSec || 30
  }
}

function openCreate() {
  isEditing.value = false
  originalStatus.value = 'ENABLED'
  currentBinding.value = null
  bindingImpact.value = null
  resetForm(null)
  selectedReleaseKey.value = 'iot-standard@1.0.0'
  editorOpen.value = true
}

async function openEdit(product) {
  isEditing.value = true
  originalStatus.value = product.status || 'ENABLED'
  currentBinding.value = null
  bindingImpact.value = null
  resetForm(product)
  selectedReleaseKey.value = product.protocolPackageId || ''
  editorOpen.value = true
  try {
    const binding = await api(`/api/v2/products/${encodeURIComponent(product.id)}/protocol-binding`)
    if (!editorOpen.value || form.id !== product.id || !isEditing.value) return
    if (binding?.protocolId && binding?.version) {
      currentBinding.value = binding
      if (!selectedReleaseKey.value) {
        const wasDirty = editorGuard.dirty()
        selectedReleaseKey.value = `${binding.protocolId}@${binding.version}`
        if (!wasDirty) editorGuard.reset()
      }
    }
  } catch {
    /* 未绑定过 v2 协议时默认选中内置标准协议 */
  }
}

async function saveProduct() {
  if (saving.value || rollingBack.value) return
  if (!form.name.trim()) {
    UiMessage.warning('请填写产品名称')
    return
  }
  if (isEditing.value && form.status === 'DISABLED' && originalStatus.value !== 'DISABLED') {
    saving.value = true
    let affected
    try {
      affected = await fetchAffectedDevices([form.id])
    } finally {
      saving.value = false
    }
    if (affected.total > 0) {
      disableConfirm.mode = 'single'
      disableConfirm.productIds = [form.id]
      disableConfirm.total = affected.total
      disableConfirm.devices = affected.devices
      disableConfirmOpen.value = true
      return
    }
  }
  await submitSaveProduct()
}

async function submitSaveProduct() {
  if (saving.value || rollingBack.value) return
  saving.value = true
  try {
    const payload = {
      id: form.id,
      updatedAt: form.updatedAt,
      protocolPackageId: selectedReleaseKey.value,
      name: form.name.trim(),
      category: form.category,
      transport: form.transport,
      payloadFormat: form.payloadFormat,
      status: form.status,
      description: form.description,
      reportIntervalSec: Number(form.reportIntervalSec) || 0,
      offlineToleranceSec: Number(form.offlineToleranceSec) || 0,
      offlineAlarmEnabled: Boolean(form.offlineAlarmEnabled),
      offlineAlarmLevel: form.offlineAlarmEnabled ? form.offlineAlarmLevel || 'MEDIUM' : '',
      thingModel: form.thingModel,
      metadata: form.metadata,
      listener: needsListener.value ? { ...form.listener } : undefined
    }
    if (isEditing.value) {
      await api(`/api/v1/products/${encodeURIComponent(form.id)}`, { method: 'PUT', body: JSON.stringify(payload) })
    } else {
      await api('/api/v1/products', { method: 'POST', body: JSON.stringify(payload) })
    }
    UiMessage.success(isEditing.value ? '产品配置已保存' : '产品已创建并绑定协议包')
    editorOpen.value = false
    await load()
  } catch (error) {
    notifyError(error)
  } finally {
    saving.value = false
  }
}

async function rollbackBinding() {
  if (saving.value || rollingBack.value || !isEditing.value || !currentBinding.value?.previousVersion) return
  rollingBack.value = true
  try {
    const next = await api(`/api/v2/products/${encodeURIComponent(form.id)}/protocol-binding/rollback`, {
      method: 'POST',
      body: '{}'
    })
    currentBinding.value = next
    editorOpen.value = false
    selectedReleaseKey.value = `${next.protocolId}@${next.version}`
    UiMessage.success(`已回滚至 ${next.protocolId} @ ${next.version}`)
    await load()
  } catch (error) {
    notifyError(error)
  } finally {
    rollingBack.value = false
  }
}

function removeProduct(row) {
  return confirmDelete({
    label: `${row.name}（${row.id}）`,
    path: `/api/v1/products/${encodeURIComponent(row.id)}`,
    onDeleted: load
  })
}

async function toggleProductStatus(row) {
  if (batchSubmitting.value || togglingProductId.value) return
  const disabling = row.status !== 'DISABLED'
  togglingProductId.value = row.id
  try {
    if (disabling) {
      const affected = await fetchAffectedDevices([row.id])
      if (affected.total > 0) {
        disableConfirm.mode = 'batch'
        disableConfirm.productIds = [row.id]
        disableConfirm.total = affected.total
        disableConfirm.devices = affected.devices
        disableConfirmOpen.value = true
        return
      }
      const ok = await confirmed(`确定停用设备模板“${row.name || row.id}”吗？`, '停用设备模板', {
        type: 'warning',
        confirmButtonText: '确定停用',
        cancelButtonText: '取消'
      })
      if (!ok) return
    }
    await executeBatchAction(disabling ? 'disable' : 'enable', [row.id])
  } finally {
    togglingProductId.value = ''
  }
}

function productActions(row) {
  const isDisabled = row.status === 'DISABLED'
  return [
    { key: 'edit', label: '编辑与协议', permission: 'PUT /api/v1/products/:id', onClick: () => openEdit(row) },
    {
      key: isDisabled ? 'enable' : 'disable',
      label: isDisabled ? '启用' : '停用',
      type: isDisabled ? 'primary' : 'warning',
      permission: 'PUT /api/v1/products/:id',
      loading: togglingProductId.value === row.id,
      disabled: batchSubmitting.value || (Boolean(togglingProductId.value) && togglingProductId.value !== row.id),
      onClick: () => toggleProductStatus(row)
    },
    {
      key: 'devices',
      label: '设备台账',
      permission: 'menu:devices',
      onClick: () => emit('navigate', 'devices', { productId: row.id })
    },
    {
      key: 'delete',
      label: '删除',
      type: 'danger',
      permission: 'DELETE /api/v1/products/:id',
      onClick: () => removeProduct(row)
    }
  ]
}

onMounted(async () => {
  const navigation = takeNavigation()
  await load()
  if (navigation?.create) openCreate()
  if (navigation?.productId) {
    const item =
      products.value.find(p => p.id === navigation.productId) ||
      (
        await api(`/api/v1/products?page=1&pageSize=20&q=${encodeURIComponent(navigation.productId)}`).catch(() => ({ items: [] }))
      ).items?.find(p => p.id === navigation.productId)
    if (item) openEdit(item)
  }
})
</script>

<template>
  <div>
    <FilterBar>
      <ui-input
        v-model="keyword"
        class="products-search"
        clearable
        maxlength="128"
        placeholder="搜索设备模板名称或编号"
        aria-label="搜索设备模板"
        @input="onSearchInput"
        @keyup.enter="applySearch"
        ><template #prefix><Search /></template
      ></ui-input>
      <ui-radio-group v-model="viewMode" class="segmented-choice-group" size="small" aria-label="视图切换">
        <ui-radio-button value="cards"><span class="view-toggle-item"><LayoutGrid />卡片</span></ui-radio-button>
        <ui-radio-button value="table"><span class="view-toggle-item"><List />列表</span></ui-radio-button>
      </ui-radio-group>
      <template #actions>
        <ui-button :loading="loading" @click="load"><RefreshCw />刷新</ui-button>
        <ui-button v-permission="'POST /api/v1/products'" type="primary" @click="openCreate"><Plus />新建设备模板</ui-button>
      </template>
    </FilterBar>

    <DataTableCard
      :title="`设备模板 · ${productTotal} 个`"
      :error="loadError"
      @retry="load()"
      :page="productPage"
      :page-size="productPageSize"
      :page-sizes="[10, 20, 50, 100]"
      :total="productTotal"
      @update:page="changePage"
      @update:page-size="changePageSize"
    >
      <div v-if="selectedProductIds.length > 0" class="product-batch-bar" role="region" aria-label="批量操作栏">
        <span class="product-batch-bar__count">已选 <strong>{{ selectedProductIds.length }}</strong> 个设备模板</span>
        <div class="product-batch-bar__actions">
          <ui-button
            v-if="viewMode === 'cards' && products.length > 1"
            size="small"
            :disabled="batchSubmitting"
            @click="toggleSelectAllCurrent(!allCurrentSelected)"
            >{{ allCurrentSelected ? '取消全选' : '全选本页' }}</ui-button
          >
          <ui-button
            v-if="can('PUT /api/v1/products/:id')"
            size="small"
            :loading="batchAction === 'enable'"
            :disabled="batchSubmitting && batchAction !== 'enable'"
            @click="runBatchAction('enable')"
            >批量启用</ui-button
          >
          <ui-button
            v-if="can('PUT /api/v1/products/:id')"
            size="small"
            :loading="batchAction === 'disable'"
            :disabled="batchSubmitting && batchAction !== 'disable'"
            @click="runBatchAction('disable')"
            >批量停用</ui-button
          >
          <ui-button
            v-if="can('DELETE /api/v1/products/:id')"
            size="small"
            type="danger"
            :loading="batchAction === 'delete'"
            :disabled="batchSubmitting && batchAction !== 'delete'"
            @click="runBatchAction('delete')"
            >批量删除</ui-button
          >
          <ui-button size="small" :disabled="batchSubmitting" @click="selectedProductIds = []">取消选择</ui-button>
        </div>
      </div>

      <div v-if="viewMode === 'cards'" class="product-cards-wrap" :class="{ 'ui-loading': loading }">
        <ui-empty
          v-if="!products.length && !loading"
          :description="keyword.trim() ? '没有符合搜索条件的设备模板' : '暂无设备模板，新建模板并绑定协议包后即可登记设备'"
        />
        <div v-else class="resource-card-grid">
          <article
            v-for="row in products"
            :key="row.id"
            class="product-card"
            :class="{ 'is-selected': selectedProductIdSet.has(row.id), 'is-disabled': row.status === 'DISABLED' }"
          >
            <header class="product-card__head">
              <div class="product-card__pick">
                <ui-checkbox
                  :model-value="selectedProductIdSet.has(row.id)"
                  :aria-label="`选择设备模板 ${row.name}`"
                  @update:model-value="checked => toggleCardSelect(row.id, checked)"
                />
                <div class="product-card__title">
                  <strong :title="row.name">{{ row.name }}</strong>
                  <small :title="row.id">{{ row.id }}</small>
                </div>
              </div>
              <StatusDot
                :tone="row.status === 'DISABLED' ? 'warning' : 'success'"
                :label="row.status === 'DISABLED' ? '已停用' : '已启用'"
              />
            </header>
            <div class="product-card__badges">
              <ui-tag size="small" type="info" round>{{ label(categories, row.category, row.category || '通用') }}</ui-tag>
              <ui-tag size="small" round>{{ transportLabel(row.transport) }} · {{ formatLabel(row.payloadFormat) }}</ui-tag>
              <ui-tag v-if="row.listener?.enabled" size="small" type="warning" round>
                {{ (row.listener.network || 'tcp').toUpperCase() }}:{{ row.listener.port }}
              </ui-tag>
            </div>
            <div class="product-card__meta">
              <span>协议包：<code>{{ row.protocolPackageId || 'iot-standard@1.0.0' }}</code></span>
              <p class="product-card__desc">{{ row.description || '暂未填写模板说明' }}</p>
            </div>
            <footer class="product-card__actions">
              <RowActions :actions="productActions(row)" />
            </footer>
          </article>
        </div>
      </div>
      <ui-table
        v-else
        :data="products"
        :row-key="row => row.id"
        :checked-row-keys="selectedProductIds"
        :loading="loading"
        :empty-text="keyword.trim() ? '没有符合搜索条件的设备模板' : '暂无设备模板，新建模板并绑定协议包后即可登记设备'"
        @selection-change="onTableSelectionChange"
      >
        <ui-table-column type="selection" width="44" />
        <ui-table-column label="模板名称" min-width="220"
          ><template #default="{ row }"
            ><b>{{ row.name }}</b
            ><small class="subline">{{ row.id }}</small></template
          ></ui-table-column
        >
        <ui-table-column label="消防品类" width="130"
          ><template #default="{ row }">{{ label(categories, row.category, row.category || '通用') }}</template></ui-table-column
        >
        <ui-table-column label="接入传输" width="150"
          ><template #default="{ row }"
            >{{ transportLabel(row.transport) }} · {{ formatLabel(row.payloadFormat) }}</template
          ></ui-table-column
        >
        <ui-table-column label="TCP/UDP 监听" width="130"
          ><template #default="{ row }">{{
            row.listener?.enabled ? `${(row.listener.network || 'tcp').toUpperCase()}:${row.listener.port}` : '—'
          }}</template></ui-table-column
        >
        <ui-table-column label="状态" width="108"
          ><template #default="{ row }"
            ><StatusDot
              :tone="row.status === 'DISABLED' ? 'warning' : 'success'"
              :label="row.status === 'DISABLED' ? '已停用' : '已启用'" /></template
        ></ui-table-column>
        <ui-table-column label="操作" fixed="right" width="230" align="right"
          ><template #default="{ row }"><RowActions :actions="productActions(row)" /></template
        ></ui-table-column>
      </ui-table>
    </DataTableCard>

    <ui-dialog
      :model-value="editorOpen"
      :title="isEditing ? '编辑设备模板与协议包绑定' : '新建设备模板并绑定协议包'"
      width="min(780px, 95vw)"
      destroy-on-close
      @update:model-value="value => value || closeEditor()"
    >
      <ui-form label-position="top">
        <div class="form-grid">
          <ui-form-item label="模板名称" required>
            <ui-input v-model="form.name" maxlength="256" placeholder="例如 某品牌光电烟感探测器" />
          </ui-form-item>
          <ui-form-item label="绑定协议包（已发布）" required>
            <ui-select v-model="selectedReleaseKey" filterable @change="onReleaseChange">
              <ui-option v-for="item in protocolReleases" :key="item.key" :value="item.key" :label="item.name" />
            </ui-select>
          </ui-form-item>
          <div
            v-if="isEditing && currentBinding && selectedReleaseKey !== currentBinding.protocolId + '@' + currentBinding.version"
            class="impact-box"
          >
            <p class="impact-tip">
              切换将影响本产品全部设备的新报文解析，历史原文保留原版本。
              <span v-if="impactLoading">正在评估升级影响…</span>
            </p>
            <div v-if="bindingImpact" class="impact-summary">
              <span>受影响设备：<b>{{ bindingImpact.totalDevices }}</b> 台（在线 {{ bindingImpact.onlineDevices }} / 离线 {{ bindingImpact.offlineDevices }}）</span>
              <span v-if="bindingImpact.addedProperties?.length">新增字段：{{ bindingImpact.addedProperties.join('、') }}</span>
              <span v-if="bindingImpact.removedProperties?.length" class="impact-warn">移除字段：{{ bindingImpact.removedProperties.join('、') }}</span>
              <span v-if="bindingImpact.changedProperties?.length">变更字段：{{ bindingImpact.changedProperties.join('、') }}</span>
              <span v-if="bindingImpact.affectedRules?.length" class="impact-warn">
                受影响规则（{{ bindingImpact.affectedRules.length }}）：{{ bindingImpact.affectedRules.map(r => `${r.name}（缺少 ${r.missingFields.join('/')}）`).join('；') }}
              </span>
              <ul v-if="bindingImpact.warnings?.length" class="impact-warnings">
                <li v-for="w in bindingImpact.warnings" :key="w">{{ w }}</li>
              </ul>
            </div>
          </div>
          <ui-form-item label="消防设备品类">
            <ui-select v-model="form.category">
              <ui-option v-for="(name, id) in categories" :key="id" :value="id" :label="name" />
            </ui-select>
          </ui-form-item>
          <ui-form-item label="产品状态">
            <ui-switch
              :model-value="form.status !== 'DISABLED'"
              active-text="启用"
              inactive-text="停用"
              @update:model-value="val => (form.status = val ? 'ENABLED' : 'DISABLED')"
            />
          </ui-form-item>
          <ui-form-item label="上报周期（秒）">
            <ui-input-number v-model="form.reportIntervalSec" :min="10" :max="604800" clearable placeholder="默认 300" />
          </ui-form-item>
          <ui-form-item label="离线容差（秒）">
            <ui-input-number v-model="form.offlineToleranceSec" :min="0" :max="86400" clearable placeholder="默认 60" />
          </ui-form-item>
          <ui-form-item label="超时离线自动告警">
            <ui-switch v-model="form.offlineAlarmEnabled" active-text="开启" inactive-text="关闭" />
          </ui-form-item>
          <ui-form-item v-if="form.offlineAlarmEnabled" label="离线告警等级">
            <ui-select v-model="form.offlineAlarmLevel">
              <ui-option value="CRITICAL" label="严重" />
              <ui-option value="HIGH" label="高危" />
              <ui-option value="MEDIUM" label="中危" />
              <ui-option value="LOW" label="低危" />
            </ui-select>
          </ui-form-item>
        </div>

        <div v-if="isEditing && currentBinding?.previousVersion" class="rollback-bar">
          <span
            >当前绑定：{{ currentBinding.protocolId }} @ {{ currentBinding.version }}（上一版本：{{
              currentBinding.previousVersion
            }}）</span
          >
          <ui-button size="small" :loading="rollingBack" @click="rollbackBinding"><RotateCcw />一键回滚</ui-button>
        </div>

        <div v-if="needsListener" class="listener-box">
          <h4>TCP / UDP 端口监听配置</h4>
          <ui-checkbox v-model="form.listener.enabled">启用该产品的内置端口监听</ui-checkbox>
          <div v-if="form.listener.enabled" class="form-grid top-gap">
            <ui-form-item label="网络协议">
              <ui-select v-model="form.listener.network">
                <ui-option value="tcp" label="TCP" />
                <ui-option value="udp" label="UDP" />
              </ui-select>
            </ui-form-item>
            <ui-form-item label="监听端口" required>
              <ui-input-number v-model="form.listener.port" :min="1" :max="65535" />
            </ui-form-item>
            <ui-form-item label="空闲超时（秒）">
              <ui-input-number v-model="form.listener.idleTimeoutSec" :min="5" :max="3600" />
            </ui-form-item>
          </div>
        </div>

        <ui-form-item label="说明">
          <ui-input v-model="form.description" type="textarea" :rows="2" />
        </ui-form-item>

        <ThingModelEditor v-model="form.thingModel" />
      </ui-form>

      <template #footer>
        <ui-button :disabled="saving || rollingBack" @click="closeEditor">取消</ui-button>
        <ui-button type="primary" :loading="saving" @click="saveProduct">保存</ui-button>
      </template>
    </ui-dialog>

    <ui-dialog v-model="disableConfirmOpen" title="停用设备模板确认" width="min(560px, 94vw)">
      <ui-alert
        type="warning"
        :closable="false"
        title="如果停用模板，对应设备也会停用"
        :description="`以下共 ${disableConfirm.total} 台关联设备将随模板一并停用并置为离线，确认继续吗？`"
      />
      <div class="affected-device-list">
        <div v-for="dev in disableConfirm.devices" :key="dev.id" class="affected-device-item">
          <div class="affected-device-item__info">
            <strong>{{ dev.name }}</strong>
            <small>{{ dev.id }}</small>
          </div>
          <StatusDot :tone="tone(enabledStatusTones, dev.status)" :label="label(enabledStatuses, dev.status)" />
        </div>
        <p v-if="disableConfirm.total > disableConfirm.devices.length" class="affected-device-more">
          仅展示前 {{ disableConfirm.devices.length }} 台，共影响 {{ disableConfirm.total }} 台设备。
        </p>
      </div>
      <template #footer>
        <ui-button :disabled="disableConfirmLoading" @click="disableConfirmOpen = false">取消</ui-button>
        <ui-button type="danger" :loading="disableConfirmLoading" @click="confirmDisableWithDevices">确定停用模板和设备</ui-button>
      </template>
    </ui-dialog>
  </div>
</template>

<style scoped>
.form-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: var(--space-3);
}
.listener-box {
  margin: var(--space-3) 0;
  padding: var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface-muted, var(--surface));
}
.listener-box h4 {
  margin: 0 0 var(--space-2);
  font-size: var(--font-size-sm);
}
.rollback-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  margin: var(--space-2) 0 var(--space-3);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-md);
  background: var(--surface-muted, var(--surface));
  font-size: var(--font-size-sm);
}
.impact-box {
  grid-column: 1 / -1;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-md);
  border: 1px solid var(--border);
  background: var(--surface-hover, var(--surface));
  font-size: var(--font-size-xs);
}
.affected-device-list {
  margin-top: var(--space-3);
  max-height: 280px;
  overflow-y: auto;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface-muted, var(--surface));
}
.affected-device-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  padding: 8px 12px;
  border-bottom: 1px solid var(--border);
}
.affected-device-item:last-child {
  border-bottom: 0;
}
.affected-device-item__info {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.affected-device-item__info strong {
  font-size: var(--font-size-sm);
  color: var(--text-strong);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.affected-device-item__info small {
  font-size: var(--font-size-xs);
  color: var(--text-subtle);
}
.affected-device-more {
  margin: 0;
  padding: 8px 12px;
  font-size: var(--font-size-xs);
  color: var(--text-subtle);
  text-align: center;
}
.impact-tip {
  margin: 0 0 var(--space-1);
  color: var(--text-secondary);
}
.impact-summary {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.impact-warn {
  color: var(--danger);
}
.impact-warnings {
  margin: 4px 0 0;
  padding-left: 18px;
  color: var(--warning);
}
.subline {
  display: block;
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}
.products-search {
  width: 260px;
}
.product-cards-wrap {
  padding: var(--space-4);
  min-height: 180px;
}
.product-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  background: var(--surface-inset);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-lg);
  transition:
    border-color 0.16s ease,
    box-shadow 0.16s ease;
}
.product-card:hover {
  border-color: var(--primary-border);
  box-shadow: var(--shadow-sm);
}
.product-card.is-disabled {
  border-left: 3px solid var(--warning);
}
.product-card.is-selected {
  border-color: var(--primary);
  box-shadow: 0 0 0 1px var(--primary-border);
}
.product-batch-bar {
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
.product-batch-bar__count strong {
  font-weight: var(--font-weight-semibold);
}
.product-batch-bar__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}
.product-card__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--space-2);
}
.product-card__pick {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  min-width: 0;
}
.product-card__title {
  min-width: 0;
}
.product-card__title strong {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-strong);
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
}
.product-card__title small {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-muted);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
}
.product-card__badges {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.product-card__meta {
  display: grid;
  gap: 6px;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}
.product-card__desc {
  margin: 0;
  color: var(--text-muted);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  min-height: 36px;
}
.product-card__actions {
  display: flex;
  justify-content: flex-end;
  margin-top: auto;
  padding-top: var(--space-3);
  border-top: 1px solid var(--border);
}
@media (max-width: 680px) {
  .products-search {
    width: 100%;
  }
}
</style>
