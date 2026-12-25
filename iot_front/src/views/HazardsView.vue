<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ClipboardCheck, RefreshCw, Search, Trash2 } from '@lucide/vue'
import { UiMessage } from '../ui/feedback.js'
import { api, formatTime, isAbort, notifyError } from '../api'
import { confirmDelete } from '../deleteAction'
import { useListLoader } from '../composables/useListLoader'
import { takeNavigation } from '../router/paths'
import DataTableCard from '../components/layout/DataTableCard.vue'
import FilterBar from '../components/layout/FilterBar.vue'
import StatusDot from '../components/layout/StatusDot.vue'
import { businessStatuses, businessStatusTones, inspectionSeverities, label, tagType, tone } from '../labels'
import { useSessionStore } from '../stores/session'

const emit = defineEmits(['navigate'])
const sessionStore = useSessionStore()

const history = ref([])
const selectedReportId = ref('')
const report = ref(null)
const page = ref(1)
const pageSize = ref(10)
const pageError = ref('')
const loading = ref(false)
const pageLoader = useListLoader(loading)

const findingSeverity = ref('')
const actionFilter = ref('')
const findingKeyword = ref('')

const severityFilterOptions = [
  { value: 'CRITICAL', label: '严重' },
  { value: 'HIGH', label: '高风险' },
  { value: 'MEDIUM', label: '关注' },
  { value: 'LOW', label: '低风险' },
  { value: 'INFO', label: '正常' }
]
const actionTagTypes = { pending: 'warning', processing: 'info', rechecked: 'primary', resolved: 'success' }
const actionLabels = { pending: '待处理', processing: '处理中', rechecked: '已复查', resolved: '已消除' }
const actionFilterOptions = [
  { value: 'pending', label: '待处理' },
  { value: 'processing', label: '处理中' },
  { value: 'rechecked', label: '已复查' },
  { value: 'resolved', label: '已消除' }
]

const actionRow = ref(null)
const actionNote = ref('')
const actionTarget = ref('')
const saving = ref(false)

const statusOf = row => row.actions?.at(-1)?.status || 'pending'

function cascadeEvidence(row) {
  const list = Array.isArray(row?.evidence) ? row.evidence : []
  const hit = list.find(ev => ev && ev.category === 'gateway_cascade')
  if (!hit) return null
  if (Number(hit.affectedChildren) > 0) {
    return { badge: `级联影响 ${hit.affectedChildren} 台子设备`, note: '主设备离线导致下挂子设备级联失联' }
  }
  if (hit.gatewayId) {
    return { badge: '主设备级联离线', note: `所属主设备 ${hit.gatewayId} 离线，建议优先排查网关` }
  }
  return { badge: '网关级联影响', note: '' }
}

const filteredItems = computed(() => {
  const items = report.value?.items || []
  const sev = findingSeverity.value
  const act = actionFilter.value
  const q = findingKeyword.value.trim().toLowerCase()
  if (!sev && !act && !q) return items
  return items.filter(row => {
    if (sev && String(row.severity || '').toUpperCase() !== sev) return false
    if (act) {
      if (row.severity === 'INFO') return false
      if (statusOf(row) !== act) return false
    }
    if (!q) return true
    const haystack = [row.deviceName, row.deviceId, row.productId, ...(row.findings || []), ...(row.repeatedFindings || [])]
      .join(' ')
      .toLowerCase()
    return haystack.includes(q)
  })
})

const hasLocalFilter = computed(() => Boolean(findingSeverity.value || actionFilter.value || findingKeyword.value.trim()))

let viewToken = 0

async function loadReportPage(nextPage = page.value, id = selectedReportId.value) {
  if (!id) {
    report.value = null
    return
  }
  const token = viewToken
  const size = pageSize.value
  try {
    const value = await pageLoader.run(signal =>
      api(`/api/v1/ai/health-inspection/reports/${encodeURIComponent(id)}?limit=${size}&offset=${(nextPage - 1) * size}`, {
        signal
      })
    )
    if (token !== viewToken) return
    page.value = nextPage
    selectedReportId.value = id
    report.value = value
    pageError.value = ''
  } catch (exception) {
    if (!isAbort(exception) && token === viewToken) pageError.value = exception.message || '巡检明细读取失败'
  }
}

async function init(preferredReportId = '') {
  pageError.value = ''
  loading.value = true
  try {
    const res = await api('/api/v1/ai/health-inspection/reports?page=1&pageSize=10')
    history.value = res.items || []
    const targetId =
      (preferredReportId && history.value.some(h => h.reportId === preferredReportId) && preferredReportId) ||
      history.value[0]?.reportId ||
      ''
    selectedReportId.value = targetId
    if (targetId) {
      await loadReportPage(1, targetId)
    } else {
      report.value = null
      loading.value = false
    }
  } catch (exception) {
    loading.value = false
    pageError.value = exception.message || '巡检记录读取失败'
  }
}

async function removeSelectedReport() {
  const id = selectedReportId.value
  if (!id) return
  await confirmDelete({
    label: `${formatTime(report.value?.generatedAt)} 巡检记录`,
    path: `/api/v1/ai/health-inspection/reports/${encodeURIComponent(id)}`,
    warning: '删除后该次巡检记录及其明细和整改记录将一并清除，不可恢复。',
    onDeleted: () => init()
  })
}

function startAction(row, status) {
  actionRow.value = row
  actionNote.value = ''
  actionTarget.value = status
}

async function submitAction() {
  if (saving.value || !actionRow.value || !actionNote.value.trim() || !report.value) return
  const row = actionRow.value
  const index = report.value.items.findIndex(r => r.deviceId === row.deviceId)
  if (index < 0) return
  saving.value = true
  try {
    await api(`/api/v1/ai/health-inspection/reports/${encodeURIComponent(report.value.reportId)}/actions`, {
      method: 'POST',
      body: JSON.stringify({
        position: (page.value - 1) * pageSize.value + index,
        deviceId: row.deviceId,
        revision: row.actions?.length || 0,
        status: actionTarget.value,
        note: actionNote.value
      })
    })
    actionRow.value = null
    await loadReportPage()
    UiMessage.success('整改记录已保存')
  } catch (e) {
    notifyError(e)
  } finally {
    saving.value = false
  }
}

onMounted(() => {
  const nav = takeNavigation()
  if (typeof nav.severity === 'string') findingSeverity.value = nav.severity
  void init(typeof nav.reportId === 'string' ? nav.reportId : '')
})

onBeforeUnmount(() => {
  viewToken += 1
  pageLoader.cancel()
})
</script>

<template>
  <div class="hazards-page">
    <FilterBar>
      <ui-select
        v-if="history.length > 1"
        :model-value="selectedReportId"
        class="hazards-batch-select"
        placeholder="选择巡检批次"
        aria-label="选择巡检批次"
        @change="id => loadReportPage(1, id)"
      >
        <ui-option
          v-for="h in history"
          :key="h.reportId"
          :value="h.reportId"
          :label="`${formatTime(h.generatedAt)} · ${h.counts?.total || 0} 台`"
        />
      </ui-select>
      <ui-select v-model="findingSeverity" class="hazards-severity-select" clearable placeholder="全部风险等级" aria-label="按风险等级筛选">
        <ui-option v-for="opt in severityFilterOptions" :key="opt.value" :value="opt.value" :label="opt.label" />
      </ui-select>
      <ui-select v-model="actionFilter" class="hazards-action-select" clearable placeholder="全部整改状态" aria-label="按整改状态筛选">
        <ui-option v-for="opt in actionFilterOptions" :key="opt.value" :value="opt.value" :label="opt.label" />
      </ui-select>
      <ui-input
        v-model="findingKeyword"
        class="hazards-keyword-input"
        clearable
        maxlength="128"
        placeholder="搜索设备名称、编号或隐患结论"
        aria-label="搜索巡检明细"
      >
        <template #prefix><Search /></template>
      </ui-input>
      <template #actions>
        <ui-button :loading="loading" @click="selectedReportId ? loadReportPage() : init()"><RefreshCw />刷新</ui-button>
        <ui-button
          v-if="selectedReportId"
          v-permission="'DELETE /api/v1/ai/health-inspection/reports/:jobId'"
          plain
          type="danger"
          @click="removeSelectedReport"
          ><Trash2 />删除记录</ui-button
        >
        <ui-button v-if="sessionStore.can('menu:inspection')" type="primary" plain @click="emit('navigate', 'inspection')"
          ><ClipboardCheck />前往智能巡检</ui-button
        >
      </template>
    </FilterBar>

    <DataTableCard
      :title="
        report
          ? hasLocalFilter
            ? `设备巡检明细与整改 · 筛选 ${filteredItems.length} / ${(report.items || []).length} 条`
            : `设备巡检明细与整改 · ${formatTime(report.generatedAt)}`
          : '设备巡检明细与整改'
      "
      :error="pageError"
      :page="page"
      :page-size="pageSize"
      :page-sizes="[10, 20, 50, 100]"
      :total="report?.totalItems || 0"
      @retry="selectedReportId ? loadReportPage() : init()"
      @update:page="loadReportPage"
      @update:page-size="
        value => {
          pageSize = value
          loadReportPage(1)
        }
      "
    >
      <ui-table v-if="report || loading" v-loading="loading" :data="filteredItems" stripe>
        <ui-table-column label="设备" min-width="190">
          <template #default="{ row }">
            <b>{{ row.deviceName || row.deviceId }}</b>
            <small class="subline">{{ row.deviceId }} · {{ row.productId }}</small>
          </template>
        </ui-table-column>
        <ui-table-column label="业务状态" width="124">
          <template #default="{ row }">
            <StatusDot
              :tone="tone(businessStatusTones, row.businessStatus)"
              :label="label(businessStatuses, row.businessStatus, row.businessStatus)"
            />
          </template>
        </ui-table-column>
        <ui-table-column label="最近上报" min-width="165">
          <template #default="{ row }">{{ formatTime(row.lastSeenAt) }}</template>
        </ui-table-column>
        <ui-table-column label="活动告警" width="96" align="center">
          <template #default="{ row }">{{ row.activeAlarmCount }}</template>
        </ui-table-column>
        <ui-table-column label="巡检结论" min-width="280">
          <template #default="{ row }">
            <ui-tag
              :type="tagType(row.severity)"
              :class="{ 'tag-critical': String(row.severity || '').toUpperCase() === 'CRITICAL' }"
              size="small"
              round
              >{{ label(inspectionSeverities, String(row.severity || '').toUpperCase(), '未分级') }}</ui-tag
            >
            <ui-tag v-if="cascadeEvidence(row)" type="warning" size="small" round class="cascade-badge">{{
              cascadeEvidence(row).badge
            }}</ui-tag>
            <small v-if="cascadeEvidence(row)?.note" class="subline">{{ cascadeEvidence(row).note }}</small>
            <small v-if="row.repeatedFindings?.length" class="subline"
              >与上次巡检重复 {{ row.repeatedFindings.length }} 项 · {{ row.repeatedFindings.join('；') }}</small
            >
            <span class="inspection-findings">{{ (row.findings || []).join('；') }}</span>
          </template>
        </ui-table-column>
        <ui-table-column label="隐患整改" width="220" fixed="right">
          <template #default="{ row }">
            <div v-if="row.severity !== 'INFO'" class="remediation-cell">
              <div class="remediation-cell__row">
                <ui-tag size="small" round :type="actionTagTypes[statusOf(row)] || 'info'">{{ actionLabels[statusOf(row)] }}</ui-tag>
                <div v-permission="'POST /api/v1/ai/health-inspection/reports/:jobId/actions'" class="remediation-cell__actions">
                  <ui-button v-if="statusOf(row) === 'pending'" size="small" plain type="primary" @click="startAction(row, 'processing')"
                    >开始处理</ui-button
                  >
                  <ui-button v-if="statusOf(row) === 'processing'" size="small" plain type="primary" @click="startAction(row, 'rechecked')"
                    >登记复查</ui-button
                  >
                  <template v-if="statusOf(row) === 'rechecked'">
                    <ui-button size="small" plain type="primary" @click="startAction(row, 'resolved')">确认消除</ui-button>
                    <ui-button size="small" @click="startAction(row, 'processing')">继续处理</ui-button>
                  </template>
                </div>
              </div>
              <details v-if="row.actions?.length" class="remediation-history">
                <summary>处理记录（{{ row.actions.length }}）</summary>
                <p v-for="(a, i) in row.actions" :key="i">
                  {{ formatTime(a.at) }} · {{ a.actor }} · {{ actionLabels[a.status] }} · {{ a.note }}
                </p>
              </details>
            </div>
            <span v-else class="remediation-empty">—</span>
          </template>
        </ui-table-column>
        <template #empty>
          <ui-empty :description="hasLocalFilter ? '当前页没有符合筛选条件的巡检明细' : '暂无巡检明细'" />
        </template>
      </ui-table>
      <div v-else class="hazards-empty">
        <strong>暂无巡检记录</strong>
        <p>请先在「智能巡检」执行一次设备扫描，生成后可随时在此查看明细并跟踪隐患整改。</p>
        <ui-button v-if="sessionStore.can('menu:inspection')" type="primary" @click="emit('navigate', 'inspection')"
          >前往智能巡检</ui-button
        >
      </div>
    </DataTableCard>

    <ui-dialog
      :model-value="!!actionRow"
      :title="'隐患整改 · ' + (actionLabels[actionTarget] || '')"
      width="440px"
      @update:model-value="
        v => {
          if (!v) actionRow = null
        }
      "
    >
      <p class="remediation-dialog-device">{{ actionRow?.deviceName || actionRow?.deviceId }}</p>
      <ui-input v-model="actionNote" type="textarea" :rows="4" maxlength="500" placeholder="填写处理措施、复查结果或消除依据" />
      <template #footer>
        <ui-button @click="actionRow = null">取消</ui-button>
        <ui-button type="primary" :loading="saving" :disabled="!actionNote.trim()" @click="submitAction">保存</ui-button>
      </template>
    </ui-dialog>
  </div>
</template>

<style scoped>
.hazards-page {
  min-width: 0;
}
.hazards-batch-select.ui-select {
  width: 220px;
}
.hazards-severity-select.ui-select,
.hazards-action-select.ui-select {
  width: 140px;
}
.hazards-keyword-input.ui-input {
  width: 260px;
}
.inspection-findings {
  margin-left: var(--space-2);
}
.cascade-badge {
  margin-left: 6px;
}
.remediation-cell {
  display: grid;
  gap: 6px;
}
.remediation-cell__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.remediation-cell__actions {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.remediation-history {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.remediation-history summary {
  cursor: pointer;
}
.remediation-history p {
  margin: 4px 0 0;
  line-height: 1.5;
}
.remediation-empty {
  color: var(--text-muted);
}
.remediation-dialog-device {
  margin: 0 0 10px;
  color: var(--text-strong);
  font-weight: 600;
}
.hazards-empty {
  padding: 36px 20px;
  text-align: center;
  color: var(--text-muted);
}
.hazards-empty strong {
  display: block;
  margin-bottom: 8px;
  color: var(--text-strong);
  font-size: 15px;
}
.hazards-empty p {
  margin: 0 0 14px;
  font-size: var(--font-size-sm);
}
@media (max-width: 767px) {
  .hazards-batch-select.ui-select,
  .hazards-severity-select.ui-select,
  .hazards-action-select.ui-select,
  .hazards-keyword-input.ui-input {
    width: 100%;
  }
}
</style>
