<script setup>
import { can } from '../permissions'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { FileText, Search, Upload } from '@lucide/vue'
import { UiMessage } from '../ui/feedback.js'

import { api, apiAll, formatTime, notifyError } from '../api'
import DataTableCard from '../components/layout/DataTableCard.vue'
import FilterBar from '../components/layout/FilterBar.vue'
import RowActions from '../components/layout/RowActions.vue'
import KnowledgeIndexStatus from '../components/KnowledgeIndexStatus.vue'
import KnowledgeBindingPanel from '../components/knowledge/KnowledgeBindingPanel.vue'
import KnowledgeUploadDialog from '../components/knowledge/KnowledgeUploadDialog.vue'
import KnowledgeDocumentDialog from '../components/knowledge/KnowledgeDocumentDialog.vue'
import { useKnowledgeBinding } from '../composables/useKnowledgeBinding'
import { confirmDelete } from '../deleteAction'
import { usePagedList } from '../composables/usePagedList'
import { formatBytes } from '../format'
import { agentKey, agentName, categoryLabel, isIndexing, needsChunkRefresh, retryable } from '../knowledge'

const emit = defineEmits(['navigate'])
const documents = ref([])
const agents = ref([])
const loading = ref(false)
const documentsError = ref('')
const documentsLoaded = ref(false)
const retrying = ref([])
const uploadDialog = ref(false)
const detailDialog = ref(false)
const selectedDocument = ref(null)
const selectedDetail = ref(null)
const detailLoading = ref(false)
const detailError = ref('')
const runtime = ref({ indexMode: '', persistentIndex: false, embeddingModel: '', indexState: { state: 'ready' } })
let rebuildTimer = 0
let disposed = false
let detailVersion = 0
const agentError = ref('')
let loadVersion = 0
const page = ref(1)
const pageSize = ref(10)
const total = ref(0)
const activeTab = ref('documents')
const keyword = ref('')
const statusFilter = ref('')
const statusOptions = [
  { value: 'INDEXED', label: '已索引' },
  { value: 'INDEXING', label: '索引中' },
  { value: 'INDEX_FAILED', label: '索引失败' },
  { value: 'UPLOADED', label: '待索引' }
]
const filteredDocuments = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  const st = statusFilter.value
  if (!q && !st) return documents.value
  return documents.value.filter(doc => {
    if (st) {
      if (st === 'INDEXING') {
        if (!isIndexing(doc)) return false
      } else if (doc.status !== st) {
        return false
      }
    }
    if (!q) return true
    return [doc.filename, doc.title, categoryLabel(doc.category), agentLabel(doc.workflowId)]
      .some(v => String(v || '').toLowerCase().includes(q))
  })
})
// 策略状态留在页面，切换到文档页签再回来时保留未保存的修改与检索测试结果。
const binding = useKnowledgeBinding(agents)

const canUpload = computed(() => can('POST /api/v1/knowledge/documents'))
// 概况统计由服务端按整个租户汇总，不随翻页变化。
const summary = ref({ documents: 0, indexed: 0, failed: 0, chunks: 0, bytes: 0 })

function agentLabel(id) {
  if (!id) return '未关联智能体'
  const agent = agents.value.find(item => agentKey(item) === id)
  return agent ? agentName(agent) : id
}

async function load(silent = false) {
  silent = silent === true
  const version = ++loadVersion
  if (!silent) loading.value = true
  if (!silent) agentError.value = ''
  try {
    const [documentResult, agentResult] = await Promise.allSettled([
      api(`/api/v1/knowledge/documents?page=${page.value}&pageSize=${pageSize.value}`),
      silent ? Promise.resolve({ items: agents.value }) : apiAll('/api/v1/ai/workflows?purpose=knowledge')
    ])
    if (version !== loadVersion) return
    if (documentResult.status === 'fulfilled') {
      const data = documentResult.value
      documentsError.value = ''
      documents.value = Array.isArray(data.items) ? data.items : []
      total.value = Number(data.total ?? documents.value.length)
      runtime.value = {
        indexMode: data.indexMode || '',
        persistentIndex: Boolean(data.persistentIndex),
        embeddingModel: data.embeddingModel || '',
        indexState: data.indexState || { state: 'ready' }
      }
      summary.value = { documents: 0, indexed: 0, failed: 0, chunks: 0, bytes: 0, ...data.summary }
      documentsLoaded.value = true
      if (detailDialog.value && selectedDocument.value) {
        const previous = selectedDocument.value
        const current = documents.value.find(item => item.id === previous.id)
        if (current) selectedDocument.value = current
        if (silent && isIndexing(previous)) await showDocument(current || previous, true)
      }
    } else {
      throw documentResult.reason
    }
    if (agentResult.status === 'fulfilled')
      agents.value = Array.isArray(agentResult.value.items) ? agentResult.value.items.filter(item => item.enabled !== false) : []
    else agentError.value = agentResult.reason?.message || '智能体列表读取失败'
    binding.syncAgents()
  } catch (error) {
    if (version === loadVersion) {
      documentsError.value = error.message || '知识文档列表读取失败'
    }
  } finally {
    if (version === loadVersion) {
      loading.value = false
      scheduleRebuildRefresh()
    }
  }
}

const { changePage, changePageSize } = usePagedList(() => load(), { page, pageSize })
function openUpload() {
  if (!canUpload.value) return
  uploadDialog.value = true
}
const seeding = ref(false)
async function importFireSeeds() {
  if (seeding.value) return
  seeding.value = true
  try {
    const workflowId = agents.value[0]?.id || 'alarm-analysis'
    const res = await api('/api/v1/knowledge/seeds/fire-safety', {
      method: 'POST',
      body: JSON.stringify({ workflowId })
    })
    UiMessage.success(`已导入 ${res.created || 0} 篇消防排查知识文档${res.skipped ? `（跳过已存在 ${res.skipped} 篇）` : ''}`)
    activeTab.value = 'documents'
    await load()
  } catch (error) {
    notifyError(error)
  } finally {
    seeding.value = false
  }
}
async function uploaded() {
  activeTab.value = 'documents'
  await load()
}
async function showDocument(document, silent = false) {
  const version = ++detailVersion
  if (!silent) {
    selectedDocument.value = document
    selectedDetail.value = null
    detailError.value = ''
    detailDialog.value = true
    detailLoading.value = true
  }
  try {
    const detail = await api(`/api/v1/knowledge/documents/${encodeURIComponent(document.id)}`)
    if (disposed || version !== detailVersion || selectedDocument.value?.id !== document.id) return
    selectedDocument.value = detail.document || document
    selectedDetail.value = detail
  } catch (error) {
    if (!disposed && version === detailVersion) detailError.value = error.message || '知识切片详情读取失败'
  } finally {
    if (!disposed && version === detailVersion) {
      detailLoading.value = false
      scheduleRebuildRefresh()
    }
  }
}

async function retryDocument(document) {
  if (!can('POST /api/v1/knowledge/documents/:id/retry') || !retryable(document) || retrying.value.includes(document.id)) return
  retrying.value = [...retrying.value, document.id]
  try {
    const updated = await api(`/api/v1/knowledge/documents/${encodeURIComponent(document.id)}/retry`, { method: 'POST' })
    documents.value = documents.value.map(item => (item.id === document.id ? updated : item))
    if (selectedDocument.value?.id === document.id) selectedDocument.value = updated
    UiMessage.success('已提交索引任务，完成后文档可供检索')
    await load(true)
  } catch (error) {
    notifyError(error)
  } finally {
    retrying.value = retrying.value.filter(id => id !== document.id)
  }
}

function documentActions(row) {
  return [
    { key: 'detail', label: '查看详情', onClick: () => showDocument(row) },
    {
      key: 'retry',
      label: needsChunkRefresh(row) ? '重新索引' : '重试索引',
      hidden: !retryable(row),
      loading: retrying.value.includes(row.id),
      disabled: retrying.value.includes(row.id),
      permission: 'POST /api/v1/knowledge/documents/:id/retry',
      onClick: () => retryDocument(row)
    },
    {
      key: 'delete',
      label: row.status === 'DELETING' ? '删除中' : '删除',
      disabled: row.status === 'DELETING',
      type: 'danger',
      permission: 'DELETE /api/v1/knowledge/documents/:id',
      onClick: () => removeDocument(row)
    }
  ]
}

// Server-reported batch counts are refreshed while a document or rebuild runs.
function scheduleRebuildRefresh() {
  clearTimeout(rebuildTimer)
  if (
    !disposed &&
    (runtime.value.indexState?.state === 'rebuilding' ||
      documents.value.some(isIndexing) ||
      (detailDialog.value && isIndexing(selectedDocument.value)))
  )
    rebuildTimer = setTimeout(() => load(true), 3000)
}
onMounted(load)
onBeforeUnmount(() => {
  disposed = true
  ++loadVersion
  ++detailVersion
  clearTimeout(rebuildTimer)
})
function removeDocument(row) {
  return confirmDelete({
    label: row.filename,
    path: `/api/v1/knowledge/documents/${encodeURIComponent(row.id)}`,
    onDeleted: async () => {
      if (selectedDocument.value?.id === row.id) detailDialog.value = false
      await load()
    },
    warning: '原文件和检索索引将一并清理，删除后无法恢复。'
  })
}
</script>

<template>
  <div class="knowledge-page">
    <section class="knowledge-summary-bar" aria-label="知识库概况">
      <div class="knowledge-summary-metrics">
        <span
          >文档 <strong>{{ documentsLoaded ? total : '—' }}</strong></span
        >
        <span
          >已索引 <strong>{{ documentsLoaded ? summary.indexed : '—' }}</strong
          ><em v-if="documentsLoaded && summary.failed" class="knowledge-stat-warn">（{{ summary.failed }} 失败）</em></span
        >
        <span
          >分片 <strong>{{ documentsLoaded ? summary.chunks : '—' }}</strong></span
        >
        <span class="knowledge-summary-engine">
          <ui-tag size="small" type="info" effect="light">{{
            documentsLoaded
              ? runtime.persistentIndex
                ? runtime.indexMode === 'postgres-pgvector'
                  ? 'pgvector'
                  : '持久化'
                : '内存索引'
              : '读取中'
          }}</ui-tag>
          <small v-if="runtime.embeddingModel">{{ runtime.embeddingModel }}</small>
        </span>
      </div>
      <div class="knowledge-intro-actions">
        <ui-button v-permission="'menu:ai'" size="small" @click="emit('navigate', 'ai')">打开智能助手</ui-button>
        <ui-button v-permission="'POST /api/v1/knowledge/seeds/fire-safety'" size="small" :loading="seeding" @click="importFireSeeds"
          >导入消防知识包</ui-button
        >
        <ui-button v-permission="'POST /api/v1/knowledge/documents'" size="small" type="primary" :disabled="!canUpload" @click="openUpload"
          ><Upload :size="14" />上传知识文档</ui-button
        >
      </div>
    </section>

    <ui-alert v-if="agentError" :title="agentError" type="warning" :closable="false" show-icon />
    <ui-alert
      v-if="documentsLoaded && !runtime.persistentIndex"
      title="当前使用内存索引，服务重启后需要重新建立文档检索索引。"
      type="warning"
      :closable="false"
      show-icon
    />
    <ui-alert
      v-if="runtime.indexState?.state === 'rebuilding'"
      :title="`知识库索引正在按新的向量模型重建（${runtime.indexState.done || 0}/${runtime.indexState.total || 0}），完成前检索结果可能不完整。`"
      type="info"
      :closable="false"
      show-icon
    />
    <ui-alert
      v-else-if="runtime.indexState?.state === 'failed'"
      :title="`知识库索引重建未完成：${runtime.indexState.error || 'Embedding API 暂不可用'}。请检查配置并重试失败文档。`"
      type="warning"
      :closable="false"
      show-icon
    />

    <ui-tabs v-model="activeTab" class="knowledge-tabs">
      <ui-tab-pane name="documents" label="文档">
        <FilterBar class="knowledge-filter-bar">
          <ui-input
            v-model="keyword"
            class="knowledge-search"
            clearable
            maxlength="128"
            placeholder="搜索文档名称/标题"
            aria-label="搜索知识文档"
          >
            <template #prefix><Search /></template>
          </ui-input>
          <ui-select v-model="statusFilter" class="knowledge-status-select" clearable placeholder="全部索引状态" aria-label="按索引状态筛选">
            <ui-option v-for="opt in statusOptions" :key="opt.value" :value="opt.value" :label="opt.label" />
          </ui-select>
          <template #actions>
            <ui-button :loading="loading" @click="load">刷新列表</ui-button>
          </template>
        </FilterBar>
        <DataTableCard
          :title="`已上传文档 · ${total} 份`"
          aria-label="已上传文档"
          :error="documentsError"
          :page="page"
          :page-size="pageSize"
          :total="total"
          @retry="load"
          @update:page="changePage"
          @update:page-size="changePageSize"
        >

          <ui-table v-loading="loading" :data="filteredDocuments" class="knowledge-table">
            <ui-table-column label="文档" min-width="280"
              ><template #default="{ row }"
                ><div class="document-name">
                  <FileText class="document-icon" />
                  <div>
                    <strong :title="row.filename">{{ row.filename }}</strong
                    ><small>{{ categoryLabel(row.category) }} · {{ formatBytes(row.metadata?.size) }}</small>
                  </div>
                </div></template
              ></ui-table-column
            >
            <ui-table-column label="关联智能体" min-width="150"
              ><template #default="{ row }">{{ agentLabel(row.workflowId) }}</template></ui-table-column
            >
            <ui-table-column label="索引状态与进度" min-width="165"
              ><template #default="{ row }"><KnowledgeIndexStatus :document="row" /></template
            ></ui-table-column>
            <ui-table-column label="内容分片" width="90" align="right"
              ><template #default="{ row }">{{ row.metadata?.chunks || 0 }}</template></ui-table-column
            >
            <ui-table-column label="上传时间" min-width="160"
              ><template #default="{ row }">{{ formatTime(row.createdAt) }}</template></ui-table-column
            >
            <ui-table-column label="操作" width="210" align="right"
              ><template #default="{ row }"><RowActions :actions="documentActions(row)" /></template
            ></ui-table-column>
            <template #empty><ui-empty :description="keyword.trim() || statusFilter ? '没有符合筛选条件的知识文档' : '还没有知识文档'" /></template>
          </ui-table>

          <div v-loading="loading" class="knowledge-mobile-list">
            <article v-for="row in filteredDocuments" :key="row.id" class="knowledge-mobile-document">
              <div class="knowledge-mobile-document-head">
                <FileText class="document-icon" />
                <div>
                  <strong>{{ row.filename }}</strong
                  ><small>{{ categoryLabel(row.category) }} · {{ formatBytes(row.metadata?.size) }}</small>
                </div>
              </div>
              <div class="knowledge-mobile-document-meta">
                <span>{{ agentLabel(row.workflowId) }}</span
                ><KnowledgeIndexStatus :document="row" />
              </div>
              <div class="knowledge-mobile-document-foot">
                <small>{{ row.metadata?.chunks || 0 }} 个分片 · {{ formatTime(row.createdAt) }}</small
                ><RowActions :actions="documentActions(row)" />
              </div>
            </article>
            <ui-empty
              v-if="!loading && !documentsError && !filteredDocuments.length"
              :description="keyword.trim() || statusFilter ? '没有符合筛选条件的知识文档' : '还没有知识文档'"
            />
          </div>
        </DataTableCard>
      </ui-tab-pane>

      <ui-tab-pane name="policy" label="检索策略">
        <KnowledgeBindingPanel :binding="binding" :agents="agents" :documents="documents" />
      </ui-tab-pane>
    </ui-tabs>

    <KnowledgeUploadDialog v-model="uploadDialog" :agents="agents" @uploaded="uploaded" @changed="load" />

    <KnowledgeDocumentDialog
      v-model="detailDialog"
      :selected-document="selectedDocument"
      :selected-detail="selectedDetail"
      :detail-loading="detailLoading"
      :detail-error="detailError"
      :agents="agents"
      :retrying="retrying"
      @retry="retryDocument"
    />
  </div>
</template>

<style scoped>
.knowledge-page {
  display: grid;
  gap: 14px;
  min-width: 0;
  padding-bottom: 24px;
}
.knowledge-summary-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 10px 16px;
  padding: 10px 14px;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-xs);
}
.knowledge-summary-metrics {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 18px;
  color: var(--text-muted);
  font-size: 13px;
}
.knowledge-summary-metrics strong {
  margin-left: 4px;
  color: var(--text-strong);
  font-size: 15px;
  font-variant-numeric: tabular-nums;
}
.knowledge-summary-metrics em {
  font-style: normal;
  font-size: 12px;
}
.knowledge-summary-engine {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.knowledge-summary-engine small {
  color: var(--text-muted);
  font-size: 12px;
}
.knowledge-intro-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  flex: none;
}
.knowledge-intro-actions .ui-button {
  margin: 0;
}
.knowledge-tabs {
  min-width: 0;
}
.knowledge-tabs :deep(.ui-tabs__list) {
  margin-bottom: 12px;
}
.knowledge-tabs :deep(.ui-tabs__trigger) {
  height: 38px;
  padding: 0 18px;
  font-size: 14px;
}
.knowledge-table {
  width: 100%;
}
.document-name {
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 12px;
}
.document-icon {
  width: 36px;
  height: 36px;
  flex: none;
  padding: 9px;
  color: var(--primary-text);
  background: var(--surface-muted);
  border-radius: 10px;
}
.document-name > div {
  min-width: 0;
  display: grid;
  gap: 3px;
}
.document-name strong {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 14px;
}
.document-name small {
  color: var(--text-muted);
  font-size: 12px;
}
.knowledge-mobile-list {
  display: none;
}
.knowledge-stats small.knowledge-stat-warn {
  color: var(--warning-text);
}
.knowledge-filter-bar {
  margin-bottom: var(--space-3);
}
.knowledge-search {
  width: 240px;
}
.knowledge-status-select {
  width: 150px;
}
:deep(.ui-card__content) {
  overflow-x: hidden;
}
@media (max-width: 900px) {
  .knowledge-stats {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
@media (max-width: 640px) {
  .knowledge-page {
    gap: 14px;
  }
  .knowledge-intro {
    align-items: flex-start;
    flex-direction: column;
    gap: 14px;
  }
  .knowledge-intro-actions {
    width: 100%;
  }
  .knowledge-intro-actions .ui-button {
    flex: 1;
    padding-inline: 8px;
  }
  .knowledge-stats > div {
    min-height: 88px;
    padding: 12px;
  }
  .knowledge-stats strong {
    font-size: 22px;
  }
  .knowledge-stats .knowledge-index-state strong {
    font-size: 16px;
  }
  .documents-heading p {
    display: none;
  }
  .knowledge-table {
    display: none;
  }
  .knowledge-mobile-list {
    min-height: 90px;
    padding: 0 16px 12px;
    display: grid;
    gap: 9px;
  }
  .knowledge-mobile-document {
    padding: 14px;
    display: grid;
    gap: 12px;
    background: var(--surface-muted);
    border-radius: 10px;
  }
  .knowledge-mobile-document-head {
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 10px;
  }
  .knowledge-mobile-document-head > div {
    min-width: 0;
    display: grid;
    gap: 3px;
  }
  .knowledge-mobile-document-head strong {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: 14px;
  }
  .knowledge-mobile-document-head small {
    color: var(--text-muted);
    font-size: 12px;
  }
  .knowledge-mobile-document-meta,
  .knowledge-mobile-document-foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    font-size: 12px;
  }
  .knowledge-mobile-document-meta span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .knowledge-mobile-document-foot small {
    color: var(--text-muted);
    font-size: 12px;
  }
}
</style>
