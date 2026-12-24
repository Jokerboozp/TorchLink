<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api, isAbort, notifyError } from '../api'
import { useListLoader } from '../composables/useListLoader'
import DataTableCard from './layout/DataTableCard.vue'
import FilterBar from './layout/FilterBar.vue'
import RowActions from './layout/RowActions.vue'
import { formatTime } from '../format.ts'

interface AuditRecord {
  id: string
  tenantId: string
  actor: string
  action: string
  targetType: string
  targetId: string
  details?: Record<string, unknown>
  createdAt: number
}

const targetTypeLabels: Record<string, string> = {
  alarm: '告警',
  device: '设备',
  product: '设备模板',
  rule: '告警规则',
  protocol: '协议',
  protocolPackage: '协议包',
  device_access_profile: '接入配置',
  notification_channel: '通知渠道',
  notification_policy: '通知策略',
  unit: '联网单位',
  building: '建筑',
  floor: '楼层',
  point: '监控点位',
  knowledge_document: '知识文档',
  user: '用户',
  role: '角色',
  apiKey: '开放密钥',
  replay: '报文回放',
  report: '报告',
  'device-health': '健康巡检'
}

const filters = reactive({
  actor: '',
  action: '',
  targetType: '',
  targetId: ''
})

const items = ref<AuditRecord[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const detail = ref<AuditRecord | null>(null)
const loader = useListLoader(loading)

function targetLabel(kind: string) {
  return targetTypeLabels[kind] || kind || '—'
}

function detailsPreview(value?: Record<string, unknown>) {
  if (!value || Object.keys(value).length === 0) return '—'
  const text = JSON.stringify(value)
  return text.length > 80 ? text.slice(0, 80) + '…' : text
}

async function load() {
  try {
    const params = new URLSearchParams({
      page: String(page.value),
      pageSize: String(pageSize.value)
    })
    if (filters.actor.trim()) params.set('actor', filters.actor.trim())
    if (filters.action.trim()) params.set('action', filters.action.trim())
    if (filters.targetType) params.set('targetType', filters.targetType)
    if (filters.targetId.trim()) params.set('targetId', filters.targetId.trim())
    const data = await loader.run((signal: AbortSignal) => api(`/api/v1/access/audits?${params.toString()}`, { signal }))
    if (!data) return
    items.value = data.items || []
    total.value = Number(data.total || 0)
  } catch (e) {
    if (!isAbort(e)) notifyError(e)
  }
}

function search() {
  page.value = 1
  void load()
}

function reset() {
  filters.actor = ''
  filters.action = ''
  filters.targetType = ''
  filters.targetId = ''
  page.value = 1
  void load()
}

function onPageChange(next: number) {
  page.value = next
  void load()
}

function onPageSizeChange(next: number) {
  pageSize.value = next
  page.value = 1
  void load()
}

onMounted(() => void load())
defineExpose({ load })
</script>

<template>
  <FilterBar class="audit-filter">
    <ui-input v-model="filters.actor" placeholder="操作人（精确）" clearable style="width: 150px" @keyup.enter="search" />
    <ui-input v-model="filters.action" placeholder="动作（如 alarm.confirm）" clearable style="width: 190px" @keyup.enter="search" />
    <ui-select v-model="filters.targetType" placeholder="目标类型" clearable style="width: 140px" @change="search">
      <ui-option v-for="(label, key) in targetTypeLabels" :key="key" :label="label" :value="key" />
    </ui-select>
    <ui-input v-model="filters.targetId" placeholder="目标编号" clearable style="width: 160px" @keyup.enter="search" />
    <template #actions>
      <ui-button type="primary" :loading="loading" @click="search">查询</ui-button>
      <ui-button @click="reset">重置</ui-button>
    </template>
  </FilterBar>
  <DataTableCard
    :title="`审计日志 · ${total} 条`"
    :page="page"
    :page-size="pageSize"
    :total="total"
    @update:page="onPageChange"
    @update:page-size="onPageSizeChange"
  >
    <ui-table v-loading="loading" :data="items" empty-text="暂无符合条件的审计记录">
      <ui-table-column label="时间" width="175">
        <template #default="{ row }">{{ formatTime(row.createdAt) }}</template>
      </ui-table-column>
      <ui-table-column prop="actor" label="操作人" width="140" />
      <ui-table-column prop="action" label="动作" width="180" />
      <ui-table-column label="目标类型" width="110">
        <template #default="{ row }">{{ targetLabel(row.targetType) }}</template>
      </ui-table-column>
      <ui-table-column prop="targetId" label="目标编号" min-width="160" />
      <ui-table-column label="详情" min-width="220">
        <template #default="{ row }">
          <span class="audit-preview">{{ detailsPreview(row.details) }}</span>
        </template>
      </ui-table-column>
      <ui-table-column label="操作" width="100" fixed="right" align="right">
        <template #default="{ row }">
          <RowActions :actions="[{ key: 'view', label: '查看', onClick: () => (detail = row) }]" />
        </template>
      </ui-table-column>
    </ui-table>
  </DataTableCard>
  <ui-dialog
    :model-value="Boolean(detail)"
    title="审计记录详情"
    width="min(640px, 92vw)"
    @update:model-value="(v: boolean) => v || (detail = null)"
  >
    <div v-if="detail" class="audit-detail">
      <ui-descriptions :column="2" border>
        <ui-descriptions-item label="时间">{{ formatTime(detail.createdAt) }}</ui-descriptions-item>
        <ui-descriptions-item label="操作人">{{ detail.actor || '—' }}</ui-descriptions-item>
        <ui-descriptions-item label="动作">{{ detail.action }}</ui-descriptions-item>
        <ui-descriptions-item label="目标">{{ targetLabel(detail.targetType) }} · {{ detail.targetId || '—' }}</ui-descriptions-item>
      </ui-descriptions>
      <pre class="audit-json">{{ JSON.stringify(detail.details || {}, null, 2) }}</pre>
    </div>
  </ui-dialog>
</template>

<style scoped>
.audit-filter {
  margin-top: 8px;
}
.audit-preview {
  font-family: var(--font-mono, monospace);
  font-size: 12px;
  color: var(--text-secondary);
}
.audit-detail {
  display: grid;
  gap: 12px;
}
.audit-json {
  margin: 0;
  padding: 12px;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface-sunken);
  color: var(--text);
  font-size: 12px;
  line-height: 1.5;
  overflow: auto;
  max-height: 360px;
}
</style>
