<script setup>
import { takeNavigation } from '../router/paths'
defineEmits(['navigate'])
import ProtocolPackageUpload from '../components/ProtocolPackageUpload.vue'
import ProtocolPreviewPanel from '../components/ProtocolPreviewPanel.vue'
import { transportLabel, statusLabel } from '../presentation'
import { computed, onMounted, ref, watch } from 'vue'
import { categories, label, parsers, runtimeStatusTones, tone } from '../labels'
import { UiMessage } from '../ui/feedback.js'
import { api, download, formatTime, isAbort, notifyError, pretty } from '../api'
import { useListLoader } from '../composables/useListLoader'
import { confirmDelete } from '../deleteAction'
import { RefreshCw, Search, Upload } from '@lucide/vue'
import DataTableCard from '../components/layout/DataTableCard.vue'
import FilterBar from '../components/layout/FilterBar.vue'
import RowActions from '../components/layout/RowActions.vue'
import StatusDot from '../components/layout/StatusDot.vue'
import { can } from '../permissions'

const protocols = ref([])
const activeTab = ref('packages')
const keyword = ref('')
const protocolPage = ref(1)
const protocolPageSize = ref(20)
const filteredProtocols = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  if (!q) return protocols.value
  return protocols.value.filter(row => {
    const newest = newestRelease(row)
    const cat = newest.artifact?.deviceCategory
    return [row.definition.name, row.definition.id, row.definition.vendor, cat, label(categories, cat, '')].some(v =>
      String(v || '')
        .toLowerCase()
        .includes(q)
    )
  })
})
const pagedProtocols = computed(() =>
  filteredProtocols.value.slice((protocolPage.value - 1) * protocolPageSize.value, protocolPage.value * protocolPageSize.value)
)
watch(keyword, () => {
  protocolPage.value = 1
})
watch(
  () => filteredProtocols.value.length,
  total => {
    protocolPage.value = Math.min(protocolPage.value, Math.max(1, Math.ceil(total / protocolPageSize.value)))
  }
)
const connectors = ref([])
const connectorsLoading = ref(false)
const connectorsError = ref('')
const connectorsLoaded = ref(false)
const connectorsLoader = useListLoader(connectorsLoading)
const listenerConnectors = computed(() => connectors.value.filter(item => Boolean(item?.profile)))
async function loadConnectors() {
  try {
    const res = await connectorsLoader.run(signal => api('/api/v1/connectors', { signal }))
    connectors.value = Array.isArray(res?.items) ? res.items : []
    connectorsError.value = ''
    connectorsLoaded.value = true
  } catch (error) {
    if (!isAbort(error)) connectorsError.value = error?.message || '协议监听运行态加载失败'
  }
}
watch(activeTab, value => {
  if (value === 'connectors' && !connectorsLoaded.value) void loadConnectors()
})
function refreshActiveTab() {
  if (activeTab.value === 'connectors') return loadConnectors()
  return load()
}
const loading = ref(false)
const result = ref(null)
const uploading = ref(false)
const switching = ref(false)
const uploadOpen = ref(false)
const previewOpen = ref(false)
const previewContext = ref(null)
const releaseOpen = ref(false)
const selectedProtocol = ref(null)
const selectedRelease = ref(null)
const versionsOpen = ref(false)
const managedProtocolId = ref('')
const managedProtocol = computed(() => protocols.value.find(item => item.definition.id === managedProtocolId.value) || null)
const productOptions = ref([])
const regressProductId = ref('')
const regressing = ref(false)
const regressResult = ref(null)

async function ensureProducts() {
  if (productOptions.value.length) return
  try {
    const res = await api('/api/v1/products?page=1&pageSize=100')
    productOptions.value = res.items || []
  } catch {
    /* 无产品读取权限时保持为空 */
  }
}

async function runRegression() {
  if (!selectedProtocol.value || !selectedRelease.value || !regressProductId.value || regressing.value) return
  regressing.value = true
  try {
    regressResult.value = await api(
      `/api/v2/protocols/${encodeURIComponent(selectedProtocol.value.id)}/releases/${encodeURIComponent(selectedRelease.value.version)}/regress`,
      { method: 'POST', body: JSON.stringify({ productId: regressProductId.value, limit: 10 }) }
    )
  } catch (error) {
    notifyError(error)
  } finally {
    regressing.value = false
  }
}

function manageVersions(row) {
  managedProtocolId.value = row.definition.id
  versionsOpen.value = true
}
function viewRelease(row, release) {
  versionsOpen.value = false
  previewOpen.value = false
  previewContext.value = null
  regressResult.value = null
  selectedProtocol.value = row.definition
  selectedRelease.value = { ...release, protocolId: row.definition.id }
  releaseOpen.value = true
  ensureProducts()
}

const canPreviewRelease = computed(() => {
  const release = selectedRelease.value
  return Boolean(
    release &&
    ['go_protocol_parser', 'iot_standard_parser'].includes(release.parserType) &&
    release.status !== 'REVOKED' &&
    can('POST /api/v2/protocols/:id/releases/:version/preview')
  )
})
const canPublishRelease = computed(
  () => selectedRelease.value?.status === 'VALIDATED' && can('POST /api/v2/protocols/:id/releases/:version/publish')
)
const canDownloadPackage = computed(
  () => Boolean(selectedRelease.value?.artifact?.packagePath) && can('GET /api/v2/protocols/:id/releases/:version/package')
)
const hasReleaseActions = computed(() => canPreviewRelease.value || canPublishRelease.value || canDownloadPackage.value)

const releaseProperties = computed(() =>
  Array.isArray(selectedRelease.value?.artifact?.properties) ? selectedRelease.value.artifact.properties : []
)
const releaseFaultCodes = computed(() => {
  const fc = selectedRelease.value?.artifact?.faultCodes
  if (!fc || typeof fc !== 'object') return []
  return Object.entries(fc)
})

const resultSummary = computed(() => {
  const release = result.value?.release || result.value
  if (!release) return []
  const rows = [
    ['协议版本', `${release.protocolId || '—'} @ ${release.version || '—'}`],
    ['状态', statusText(release.status)],
    ['运行方式', `${transportLabel(release.transport)} · ${label(parsers, release.parserType, 'Go 协议包')}`]
  ]
  if (release.artifact?.workerMode) rows.push(['执行模式', release.artifact.workerMode === 'serve' ? '常驻 Worker 池' : '单次执行'])
  if (release.artifact?.sha256) rows.push(['SHA256', String(release.artifact.sha256).slice(0, 16) + '…'])
  if (release.createdAt) rows.push(['创建时间', formatTime(release.createdAt)])
  return rows
})

const loader = useListLoader(loading)
const loadError = ref('')
async function load() {
  try {
    const res = await loader.run(signal => api('/api/v2/protocols', { signal }))
    protocols.value = res.items || []
    loadError.value = ''
  } catch (error) {
    if (!isAbort(error)) loadError.value = error?.message || '协议列表加载失败'
  }
}

async function publishRelease(protocolId, version) {
  switching.value = true
  try {
    result.value = await api(`/api/v2/protocols/${encodeURIComponent(protocolId)}/releases/${encodeURIComponent(version)}/publish`, {
      method: 'POST',
      body: '{}'
    })
    UiMessage.success(`已发布 ${protocolId} @ ${version}`)
    releaseOpen.value = false
    await load()
  } catch (error) {
    notifyError(error)
  } finally {
    switching.value = false
  }
}

async function downloadPackageRelease(protocolId, release) {
  try {
    await download(
      `/api/v2/protocols/${encodeURIComponent(protocolId)}/releases/${encodeURIComponent(release.version)}/package`,
      `${protocolId}-${release.version}.zip`
    )
  } catch (error) {
    notifyError(error)
  }
}

function removeProtocol(row) {
  if (row.definition.id === 'iot-standard') return
  return confirmDelete({
    label: `${row.definition.name}（${row.definition.id}）`,
    path: `/api/v2/protocols/${encodeURIComponent(row.definition.id)}`,
    onDeleted: load
  })
}

function removeRelease(protocol, release) {
  return confirmDelete({
    label: `${protocol.definition.id} @ ${release.version}`,
    path: `/api/v2/protocols/${encodeURIComponent(protocol.definition.id)}/releases/${encodeURIComponent(release.version)}`,
    onDeleted: load
  })
}

function newestRelease(row) {
  const list = row.releases || []
  return list.find(item => item.status === 'PUBLISHED') || list[0] || {}
}
const releaseCount = computed(() => protocols.value.reduce((sum, item) => sum + (item.releases?.length || 0), 0))
const statusText = value => statusLabel(value) || value || '—'
const statusType = value => (value === 'PUBLISHED' ? 'success' : value === 'REVOKED' ? 'danger' : 'warning')

function protocolActions(row) {
  const newest = newestRelease(row)
  const actions = [{ key: 'versions', label: '版本管理', onClick: () => manageVersions(row) }]
  if (newest.version) {
    actions.unshift({ key: 'detail', label: '查看详情', onClick: () => viewRelease(row, newest) })
  }
  if (row.definition.id !== 'iot-standard') {
    actions.push({
      key: 'delete',
      label: '删除',
      type: 'danger',
      permission: 'DELETE /api/v2/protocols/:id',
      onClick: () => removeProtocol(row)
    })
  }
  return actions
}

onMounted(async () => {
  const nav = takeNavigation()
  await load()
  if (nav?.preview && nav.protocolId && nav.version) {
    const row = protocols.value.find(item => item.definition.id === nav.protocolId)
    const rel = row?.releases?.find(item => item.version === nav.version)
    if (row && rel) {
      selectedProtocol.value = row.definition
      selectedRelease.value = { ...rel, protocolId: row.definition.id }
      previewContext.value = {
        productId: nav.productId || '',
        deviceId: nav.deviceId || '',
        rawMessageId: nav.rawMessageId || '',
        protocolId: nav.protocolId,
        version: nav.version
      }
      previewOpen.value = true
    }
  }
})
</script>

<template>
  <div>
    <ui-tabs v-model="activeTab" class="protocols-tabs">
      <ui-tab-pane name="packages" label="协议包列表" />
      <ui-tab-pane
        name="connectors"
        :label="connectorsLoaded ? `协议监听运行态 · ${listenerConnectors.length}` : '协议监听运行态'"
      />
    </ui-tabs>
    <FilterBar>
      <ui-input
        v-if="activeTab === 'packages'"
        v-model="keyword"
        class="protocols-search"
        clearable
        maxlength="128"
        placeholder="搜索协议包名称、编号或消防品类"
        aria-label="搜索协议包"
      >
        <template #prefix><Search /></template>
      </ui-input>
      <span v-else class="protocols-runtime-hint">展示已启用的产品与通道 TCP/UDP 端口监听运行状态与活跃连接数。</span>
      <template #actions>
        <ui-button :loading="activeTab === 'connectors' ? connectorsLoading : loading" @click="refreshActiveTab"
          ><RefreshCw />刷新</ui-button
        >
        <ui-button
          v-if="activeTab === 'packages'"
          v-permission="'POST /api/v2/protocols/packages'"
          type="primary"
          @click="uploadOpen = true"
          ><Upload />上传协议包 (.zip)</ui-button
        >
      </template>
    </FilterBar>
    <DataTableCard
      v-if="activeTab === 'packages'"
      :title="`协议包管理 · ${filteredProtocols.length} 个协议 · ${releaseCount} 个版本`"
      :error="loadError"
      @retry="load()"
      :page="protocolPage"
      :page-size="protocolPageSize"
      :page-sizes="[10, 20, 50, 100]"
      :total="filteredProtocols.length"
      @update:page="value => (protocolPage = value)"
      @update:page-size="
        value => {
          protocolPageSize = value
          protocolPage = 1
        }
      "
    >
      <ui-table
        :data="pagedProtocols"
        :loading="loading"
        :empty-text="keyword.trim() ? '没有符合搜索条件的协议包' : '暂无协议包，请上传使用 proto-pack 打包的 Go 协议包 (.zip)'"
      >
        <ui-table-column label="协议包" min-width="230"
          ><template #default="{ row }"
            ><b>{{ row.definition.name }}</b
            ><small class="subline">{{ row.definition.id }} · {{ row.definition.vendor || '自定义' }}</small></template
          ></ui-table-column
        >
        <ui-table-column label="最新版本" width="140" show-overflow-tooltip
          ><template #default="{ row }">{{ newestRelease(row).version || '—' }}</template></ui-table-column
        >
        <ui-table-column label="消防品类" width="130"
          ><template #default="{ row }">{{
            label(categories, newestRelease(row).artifact?.deviceCategory, '通用')
          }}</template></ui-table-column
        >
        <ui-table-column label="传输与解析" min-width="200"
          ><template #default="{ row }"
            >{{ transportLabel(newestRelease(row).transport) }} ·
            {{ label(parsers, newestRelease(row).parserType, 'Go 协议包') }}</template
          ></ui-table-column
        >
        <ui-table-column label="状态" width="110"
          ><template #default="{ row }"
            ><StatusDot
              :tone="
                statusType(newestRelease(row).status) === 'success'
                  ? 'success'
                  : statusType(newestRelease(row).status) === 'danger'
                    ? 'danger'
                    : 'warning'
              "
              :label="statusText(newestRelease(row).status)" /></template
        ></ui-table-column>
        <ui-table-column label="版本数" width="85"
          ><template #default="{ row }">{{ row.releases?.length || 0 }}</template></ui-table-column
        >
        <ui-table-column label="操作" fixed="right" width="200" align="right"
          ><template #default="{ row }"><RowActions :actions="protocolActions(row)" /></template
        ></ui-table-column>
      </ui-table>
    </DataTableCard>

    <DataTableCard
      v-else
      :title="`协议监听运行态 · ${listenerConnectors.length} 个监听实例`"
      :error="connectorsError"
      @retry="loadConnectors()"
    >
      <ui-table
        :data="listenerConnectors"
        :loading="connectorsLoading"
        empty-text="当前没有已配置的 TCP/UDP 协议监听，可在产品配置中开启端口监听"
      >
        <ui-table-column label="监听实例" min-width="220">
          <template #default="{ row }">
            <b>{{ row.productName || row.profile?.productId || row.profile?.id || '未命名监听' }}</b>
            <small class="subline">{{
              row.productName
                ? row.profile?.productId || row.profile?.id
                : row.profile?.id && row.profile?.id !== row.profile?.productId
                  ? row.profile.id
                  : ''
            }}</small>
          </template>
        </ui-table-column>
        <ui-table-column label="网络与端口" width="190">
          <template #default="{ row }">
            <code>{{ String(row.profile?.network || row.type || 'TCP').toUpperCase() }}://{{ row.profile?.host || '0.0.0.0' }}:{{ row.profile?.port || '—' }}</code>
          </template>
        </ui-table-column>
        <ui-table-column label="运行状态" min-width="180">
          <template #default="{ row }">
            <StatusDot
              :tone="tone(runtimeStatusTones, row.profile?.runtimeStatus || 'STOPPED')"
              :label="statusText(row.profile?.runtimeStatus || 'STOPPED')"
            />
            <small v-if="row.profile?.lastError" class="subline connector-error-text">{{ row.profile.lastError }}</small>
          </template>
        </ui-table-column>
        <ui-table-column label="活跃会话" width="100" align="right">
          <template #default="{ row }">{{ row.sessions?.length || 0 }}</template>
        </ui-table-column>
        <ui-table-column label="关联设备" width="100" align="right">
          <template #default="{ row }">{{ row.recentDevices?.length || 0 }}</template>
        </ui-table-column>
      </ui-table>
    </DataTableCard>

    <ui-dialog
      v-model="versionsOpen"
      class="protocol-versions-dialog"
      :title="`${managedProtocol?.definition.name || '协议包'} · 版本管理`"
      width="min(880px, 96vw)"
      destroy-on-close
    >
      <template v-if="managedProtocol">
        <p class="versions-summary">
          {{ managedProtocol.definition.id }} · 共 {{ managedProtocol.releases?.length || 0 }} 个版本。删除前请确认该版本未被产品引用。
        </p>
        <ui-table :data="managedProtocol.releases || []" stripe empty-text="暂无版本">
          <ui-table-column label="版本" min-width="120"
            ><template #default="{ row }"
              ><strong>{{ row.version }}</strong></template
            ></ui-table-column
          >
          <ui-table-column label="状态" width="100"
            ><template #default="{ row }"
              ><ui-tag :type="statusType(row.status)" round>{{ statusText(row.status) }}</ui-tag></template
            ></ui-table-column
          >
          <ui-table-column label="运行模式" width="130"
            ><template #default="{ row }">{{
              row.parserType === 'iot_standard_parser'
                ? '内置标准'
                : row.artifact?.workerMode === 'serve'
                  ? '常驻 Worker'
                  : '进程执行'
            }}</template></ui-table-column
          >
          <ui-table-column label="创建时间" min-width="165"
            ><template #default="{ row }">{{ row.createdAt ? formatTime(row.createdAt) : '内置' }}</template></ui-table-column
          >
          <ui-table-column label="操作" width="168" align="right"
            ><template #default="{ row }"
              ><RowActions
                :actions="[
                  { key: 'detail', label: '详情', onClick: () => viewRelease(managedProtocol, row) },
                  ...(managedProtocol.definition.id !== 'iot-standard'
                    ? [
                        {
                          key: 'delete',
                          label: '删除',
                          type: 'danger',
                          permission: 'DELETE /api/v2/protocols/:id/releases/:version',
                          onClick: () => removeRelease(managedProtocol, row)
                        }
                      ]
                    : [])
                ]" /></template
          ></ui-table-column>
        </ui-table>
      </template>
    </ui-dialog>

    <ui-dialog v-model="releaseOpen" title="协议包版本详情" width="min(760px, 94vw)" destroy-on-close>
      <template v-if="selectedProtocol && selectedRelease">
        <ui-descriptions :column="2" border>
          <ui-descriptions-item label="协议包">{{ selectedProtocol.name }} · {{ selectedProtocol.id }}</ui-descriptions-item>
          <ui-descriptions-item label="版本">{{ selectedRelease.version }}</ui-descriptions-item>
          <ui-descriptions-item label="状态"
            ><ui-tag :type="statusType(selectedRelease.status)" round>{{
              statusText(selectedRelease.status)
            }}</ui-tag></ui-descriptions-item
          >
          <ui-descriptions-item label="消防设备品类">{{
            label(categories, selectedRelease.artifact?.deviceCategory, '通用')
          }}</ui-descriptions-item>
          <ui-descriptions-item label="传输与格式"
            >{{ transportLabel(selectedRelease.transport) }} · {{ (selectedRelease.payloadFormat || 'json').toUpperCase() }}</ui-descriptions-item
          >
          <ui-descriptions-item label="执行模式">{{
            selectedRelease.parserType === 'iot_standard_parser'
              ? '内置标准解析器'
              : selectedRelease.artifact?.workerMode === 'serve'
                ? '常驻 Worker 池'
                : '单次子进程'
          }}</ui-descriptions-item>
          <ui-descriptions-item v-if="selectedRelease.artifact?.platform" label="目标架构">{{
            selectedRelease.artifact.platform
          }}</ui-descriptions-item>
          <ui-descriptions-item v-if="selectedRelease.artifact?.testCases" label="内置样例校验"
            >{{ selectedRelease.artifact.testCases }} 项通过</ui-descriptions-item
          >
          <ui-descriptions-item v-if="selectedRelease.artifact?.sha256" label="二进制 SHA256" :span="2"
            ><code>{{ selectedRelease.artifact.sha256 }}</code></ui-descriptions-item
          >
        </ui-descriptions>

        <div v-if="releaseProperties.length" class="meta-section">
          <h4>自描述物模型属性（{{ releaseProperties.length }}）</h4>
          <ui-table :data="releaseProperties" size="small">
            <ui-table-column label="标识" prop="code" width="160" />
            <ui-table-column label="名称" prop="name" width="140" />
            <ui-table-column label="类型" prop="type" width="90" />
            <ui-table-column label="单位" prop="unit" width="80" />
            <ui-table-column label="范围" min-width="110"
              ><template #default="{ row }">{{
                row.min != null || row.max != null ? `${row.min ?? '—'} ~ ${row.max ?? '—'}` : '—'
              }}</template></ui-table-column
            >
          </ui-table>
        </div>

        <div v-if="releaseFaultCodes.length" class="meta-section">
          <h4>厂家故障码词典（{{ releaseFaultCodes.length }}）</h4>
          <ui-descriptions :column="1" border size="small">
            <ui-descriptions-item v-for="[code, desc] in releaseFaultCodes" :key="code" :label="code">{{
              desc
            }}</ui-descriptions-item>
          </ui-descriptions>
        </div>

        <section
          v-if="can('POST /api/v2/protocols/:id/releases/:version/regress') && productOptions.length"
          class="meta-section regress-box"
        >
          <h4>历史原文抽样回归</h4>
          <div class="regress-bar">
            <ui-select v-model="regressProductId" filterable placeholder="选择要抽样验证的产品" style="min-width: 240px">
              <ui-option v-for="p in productOptions" :key="p.id" :value="p.id" :label="`${p.name}（${p.id}）`" />
            </ui-select>
            <ui-button size="small" type="primary" plain :disabled="!regressProductId" :loading="regressing" @click="runRegression"
              >抽样回归（最近 10 条）</ui-button
            >
          </div>
          <div v-if="regressResult" class="regress-summary">
            <p>
              共抽样 <b>{{ regressResult.total }}</b> 条：通过 <b>{{ regressResult.passed }}</b> · 存在差异
              <b>{{ regressResult.changed }}</b> · 失败 <b>{{ regressResult.failed }}</b>
            </p>
            <ui-table v-if="regressResult.items?.length" :data="regressResult.items" empty-text="暂无历史原始报文">
              <ui-table-column prop="deviceId" label="设备" width="140" />
              <ui-table-column label="结果" width="90"
                ><template #default="{ row }">{{
                  row.status === 'passed' ? '一致' : row.status === 'changed' ? '有差异' : '失败'
                }}</template></ui-table-column
              >
              <ui-table-column label="说明" min-width="220"
                ><template #default="{ row }">
                  <span v-if="row.error">{{ row.error }}</span>
                  <span v-else-if="row.status === 'changed'"
                    >{{ row.addedKeys?.length ? `新增: ${row.addedKeys.join(',')} ` : ''
                    }}{{ row.removedKeys?.length ? `移除: ${row.removedKeys.join(',')} ` : ''
                    }}{{ row.changedKeys?.length ? `变化: ${row.changedKeys.join(',')}` : '' }}</span
                  >
                  <span v-else>{{ row.messageType || '解析通过' }}</span>
                </template></ui-table-column
              >
            </ui-table>
          </div>
        </section>

        <div class="release-buttons release-detail-actions">
          <ui-button
            v-if="canPreviewRelease"
            v-permission="'POST /api/v2/protocols/:id/releases/:version/preview'"
            plain
            type="primary"
            @click="
              () => {
                releaseOpen = false
                previewOpen = true
              }
            "
            >解析预览</ui-button
          >
          <ui-button
            v-if="canPublishRelease"
            v-permission="'POST /api/v2/protocols/:id/releases/:version/publish'"
            plain
            type="primary"
            :loading="switching"
            @click="publishRelease(selectedProtocol.id, selectedRelease.version)"
            >发布</ui-button
          >
          <ui-button
            v-if="canDownloadPackage"
            v-permission="'GET /api/v2/protocols/:id/releases/:version/package'"
            plain
            @click="downloadPackageRelease(selectedProtocol.id, selectedRelease)"
            >下载 .zip</ui-button
          >
          <span v-if="!hasReleaseActions" class="muted-text">暂无可执行操作</span>
        </div>
      </template>
    </ui-dialog>

    <ui-dialog v-model="previewOpen" title="协议包解析预览" width="min(860px, 94vw)" destroy-on-close>
      <ProtocolPreviewPanel
        v-if="previewOpen && selectedRelease"
        :context="previewContext"
        :initial-protocol-id="selectedRelease.protocolId"
        :initial-version="selectedRelease.version"
      />
    </ui-dialog>

    <ui-dialog
      v-model="uploadOpen"
      title="上传预编译 Go 协议包"
      width="min(640px, 94vw)"
      :close-on-click-modal="false"
      :close-on-press-escape="!uploading"
      :show-close="!uploading"
      destroy-on-close
    >
      <ProtocolPackageUpload
        v-if="uploadOpen"
        @busy="uploading = $event"
        @saved="
          value => {
            result = value
            uploadOpen = false
            load()
          }
        "
      />
    </ui-dialog>

    <section v-if="result" class="recent-result" aria-label="最近操作结果">
      <strong>最近上传/发布结果</strong>
      <dl>
        <template v-for="[name, value] in resultSummary" :key="name">
          <dt>{{ name }}</dt>
          <dd>{{ value }}</dd>
        </template>
      </dl>
      <details class="technical-details">
        <summary>原始数据</summary>
        <pre>{{ pretty(result) }}</pre>
      </details>
    </section>
  </div>
</template>

<style scoped>
.protocols-tabs {
  margin-bottom: var(--space-4);
}
.protocols-search {
  width: 320px;
  max-width: 100%;
}
.protocols-runtime-hint {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
.connector-error-text {
  color: var(--danger-text);
}
.versions-summary {
  margin: 0 0 var(--space-3);
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
.meta-section {
  margin-top: var(--space-4);
}
.meta-section h4 {
  margin: 0 0 var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}
.release-detail-actions {
  margin-top: var(--space-4);
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}
.recent-result {
  margin-top: var(--space-4);
  padding: var(--space-3) var(--space-4);
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  font-size: var(--font-size-sm);
}
.recent-result dl {
  display: grid;
  grid-template-columns: max-content minmax(0, 1fr);
  gap: var(--space-1) var(--space-4);
  margin: var(--space-2) 0;
}
.recent-result dt {
  color: var(--text-muted);
}
.recent-result dd {
  margin: 0;
}
.subline {
  display: block;
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}
.regress-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  margin-bottom: var(--space-2);
}
.regress-summary p {
  margin: 0 0 var(--space-2);
  font-size: var(--font-size-sm);
}
</style>
