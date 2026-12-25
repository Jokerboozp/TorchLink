<script setup>
// 页面统一接收父级导航事件，避免多根节点透传监听器警告。
defineEmits(['navigate'])
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { Search } from '@lucide/vue'
import { UiMessage } from '../ui/feedback.js'
import { api, download, formatTime, isAbort, notifyError, session } from '../api'
import { useListLoader } from '../composables/useListLoader'
import DataTableCard from '../components/layout/DataTableCard.vue'
import { categories, businessStatuses, inspectionSeverities, label, tagType } from '../labels'
import MarkdownContent from '../components/MarkdownContent.vue'
import { permissionState } from '../permissions'
import { useSessionStore } from '../stores/session'
import { loadHealthInspection, saveHealthInspection } from '../healthInspectionState'

const sessionStore = useSessionStore()
const inspectionSchedule = computed(() => sessionStore.capabilities?.inspectionSchedule || null)
function formatScheduleInterval(raw) {
  const text = String(raw || '').trim()
  if (!text) return ''
  const h = text.match(/^(\d+)h(?:0m(?:0s)?)?$/)
  if (h) return `${h[1]} 小时`
  const m = text.match(/^(\d+)m(?:0s)?$/)
  if (m) return `${m[1]} 分钟`
  return text
}
const scheduleSummary = computed(() => {
  const sched = inspectionSchedule.value
  if (!sched?.enabled) return ''
  if (sched.dailyAt) return `每日 ${sched.dailyAt} 自动巡检（CST）`
  if (sched.interval) return `每 ${formatScheduleInterval(sched.interval)} 自动巡检`
  return '已开启定时自动巡检'
})
function triggerSourceLabel(item) {
  return item?.triggerSource === 'scheduled' ? '定时' : '手动'
}
const inspectionStorage = typeof window !== 'undefined' ? window.sessionStorage : null
const inspectionIdentity = () => ({ tenant: session.tenant, user: session.user, accessVersion: permissionState.accessVersion })
const report = ref(loadHealthInspection(inspectionStorage, inspectionIdentity()))
const progress = ref(null)
const loading = ref(false)
const downloading = ref(false)
const page = ref(1)
const pageSize = ref(10)
const scope = ref({ siteId: '', buildingId: '', deviceCategory: '', checkers: [] })
const sites = ref({ units: [], buildings: [] })
const buildings = computed(() => (sites.value.buildings || []).filter(b => !scope.value.siteId || b.unitId === scope.value.siteId))
const checkers = computed(() => (sessionStore.capabilities?.inspectionCheckers || []).filter(c => c.enabled))
const history = ref([])
const historyPage = ref(1)
const hasMore = ref(false)
const historyLoading = ref(false)
const compareId = ref('')
const comparison = computed(() => history.value.find(r => r.reportId === compareId.value))
const actionTagTypes = { pending: 'warning', processing: 'info', rechecked: 'primary', resolved: 'success' }
const actionLabels = { pending: '待处理', processing: '处理中', rechecked: '已复查', resolved: '已消除' }
const actionRow = ref(null)
const actionNote = ref('')
const actionTarget = ref('')
const saving = ref(false)
const statusOf = row => row.actions?.at(-1)?.status || 'pending'
function scopeLabel(s) {
  const unit = (sites.value.units || []).find(u => u.id === s?.siteId)?.name || s?.siteId
  const building = (sites.value.buildings || []).find(b => b.id === s?.buildingId)?.name || s?.buildingId
  return [unit, building, categories[s?.deviceCategory] || s?.deviceCategory].filter(Boolean).join(' / ') || '全部设备'
}
async function loadHistory(n = 1) {
  if (historyLoading.value) return
  historyLoading.value = true
  try {
    const res = await api(`/api/v1/ai/health-inspection/reports?page=${n}&pageSize=30`)
    history.value = res.items || []
    hasMore.value = !!res.hasMore
    historyPage.value = n
    compareId.value = ''
  } catch (e) {
    notifyError(e)
  } finally {
    historyLoading.value = false
  }
}
function startAction(row, status) {
  actionRow.value = row
  actionNote.value = ''
  actionTarget.value = status
}
async function submitAction() {
  if (saving.value || !actionRow.value || !actionNote.value.trim()) return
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
const pageError = ref('')
const pageLoading = ref(false)
const pageLoader = useListLoader(pageLoading)
const error = ref('')
const progressPercentage = computed(() => Math.max(0, Math.min(100, Number(progress.value?.progress || 0))))
const progressStatus = computed(() =>
  progress.value?.status === 'failed' ? 'exception' : progress.value?.status === 'succeeded' ? 'success' : undefined
)
const inspectionRunning = computed(() => loading.value || progress.value?.status === 'running')
const counts = computed(() => report.value?.counts || {})
const findingSeverity = ref('')
const findingKeyword = ref('')
const severityFilterOptions = [
  { value: 'CRITICAL', label: '严重' },
  { value: 'HIGH', label: '高风险' },
  { value: 'MEDIUM', label: '关注' },
  { value: 'LOW', label: '低风险' },
  { value: 'INFO', label: '正常' }
]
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
const filteredReportItems = computed(() => {
  const items = report.value?.items || []
  const sev = findingSeverity.value
  const q = findingKeyword.value.trim().toLowerCase()
  if (!sev && !q) return items
  return items.filter(row => {
    if (sev && String(row.severity || '').toUpperCase() !== sev) return false
    if (!q) return true
    const haystack = [row.deviceName, row.deviceId, row.productId, ...(row.findings || []), ...(row.repeatedFindings || [])]
      .join(' ')
      .toLowerCase()
    return haystack.includes(q)
  })
})
let progressTimer = 0
let viewToken = 0

function stopProgressPolling() {
  if (progressTimer) clearTimeout(progressTimer)
  progressTimer = 0
}

function scheduleProgressPolling(token) {
  stopProgressPolling()
  progressTimer = setTimeout(() => pollProgress(token, true), 1000)
}

function formatRemaining(value) {
  const milliseconds = Number(value || 0)
  if (milliseconds <= 0) return '即将完成'
  const seconds = Math.ceil(milliseconds / 1000)
  if (seconds < 60) return `约 ${seconds} 秒`
  const minutes = Math.floor(seconds / 60)
  const remainder = seconds % 60
  return remainder ? `约 ${minutes} 分 ${remainder} 秒` : `约 ${minutes} 分钟`
}

function handleProgress(value, token, announce = false) {
  if (token !== viewToken || !value) return
  const previous = progress.value
  progress.value = value.status === 'idle' ? null : value
  if (value.status === 'running') {
    error.value = ''
    loading.value = true
    scheduleProgressPolling(token)
    return
  }
  loading.value = false
  stopProgressPolling()
  if (value.status === 'succeeded' && value.report) {
    report.value = value.report
    page.value = 1
    pageError.value = ''
    saveHealthInspection(inspectionStorage, inspectionIdentity(), value.report)
    void loadReportPage(1)
    void loadHistory()
    if (announce && previous?.status === 'running') UiMessage.success('设备健康巡检已完成')
  }
  if (value.status === 'failed') {
    error.value = value.error || '智能巡检失败，请稍后重试'
    if (announce) notifyError(new Error(error.value))
  }
}

async function pollProgress(token = viewToken, announce = true) {
  if (token !== viewToken) return
  try {
    const value = await api('/api/v1/ai/health-inspection/progress')
    handleProgress(value, token, announce)
  } catch (exception) {
    if (token !== viewToken) return
    stopProgressPolling()
    loading.value = false
    if (exception?.status === 404) {
      progress.value = null
      return
    }
    error.value = exception.message || '智能巡检进度读取失败'
    if (progress.value?.status === 'running') {
      loading.value = true
      scheduleProgressPolling(token)
    }
  }
}

async function loadProgress() {
  error.value = ''
  await pollProgress(viewToken, false)
}

async function run() {
  if (inspectionRunning.value) return
  error.value = ''
  const resume = progress.value?.status === 'interrupted' ? progress.value.jobId : ''
  loading.value = true
  stopProgressPolling()
  const token = viewToken
  try {
    const job = await api('/api/v1/ai/health-inspection/run' + (resume ? '?resumeJobId=' + encodeURIComponent(resume) : ''), {
      method: 'POST',
      body: JSON.stringify(resume ? {} : scope.value)
    })
    handleProgress(job, token)
  } catch (exception) {
    if (token !== viewToken) return
    loading.value = false
    error.value = exception.message || '智能巡检启动失败'
    notifyError(exception)
  }
}

async function loadReportPage(nextPage = page.value, id = report.value?.reportId || progress.value?.jobId) {
  if (!id) return
  const view = viewToken
  const size = pageSize.value
  try {
    const value = await pageLoader.run(signal =>
      api(`/api/v1/ai/health-inspection/reports/${encodeURIComponent(id)}?limit=${size}&offset=${(nextPage - 1) * size}`, {
        signal
      })
    )
    if (view !== viewToken) return
    page.value = nextPage
    report.value = value
    if (compareId.value === id) compareId.value = ''
    pageError.value = ''
    saveHealthInspection(inspectionStorage, inspectionIdentity(), { ...value, items: [] })
  } catch (exception) {
    if (!isAbort(exception) && view === viewToken) pageError.value = exception.message || '巡检明细读取失败'
  }
}

async function downloadPDF() {
  if (!report.value || downloading.value || inspectionRunning.value) return
  downloading.value = true
  try {
    const stamp = new Date(Number(report.value.generatedAt || Date.now())).toISOString().replace(/[:.]/g, '-')
    await download(
      `/api/v1/ai/health-inspection/pdf?jobId=${encodeURIComponent(report.value.reportId || progress.value?.jobId || '')}`,
      `智能巡检结果_${stamp}.pdf`,
      { method: 'POST', body: '{}' }
    )
    UiMessage.success('巡检结果文档已下载')
  } catch (exception) {
    notifyError(exception)
  } finally {
    downloading.value = false
  }
}

onMounted(async () => {
  await loadProgress()
  if (!history.value.length) void loadHistory()
  if (sessionStore.can('menu:sites')) {
    try {
      sites.value = await api('/api/v1/sites')
    } catch (e) {
      notifyError(e)
    }
  }
})
onBeforeUnmount(() => {
  viewToken += 1
  stopProgressPolling()
})
</script>

<template>
  <div class="inspection-page">
    <section class="filter-panel" aria-label="巡检范围与操作">
      <div class="inspection-toolbar-row">
        <div class="inspection-filters">
          <template v-if="sessionStore.can('menu:sites')">
            <ui-select v-model="scope.siteId" clearable filterable placeholder="全部单位" @change="scope.buildingId = ''">
              <ui-option v-for="u in sites.units" :key="u.id" :label="u.name" :value="u.id" />
            </ui-select>
            <ui-select v-model="scope.buildingId" clearable filterable placeholder="全部建筑">
              <ui-option v-for="b in buildings" :key="b.id" :label="b.name" :value="b.id" />
            </ui-select>
          </template>
          <ui-select v-model="scope.deviceCategory" clearable filterable allow-create placeholder="全部品类或输入品类代码">
            <ui-option v-for="(name, id) in categories" :key="id" :label="name" :value="id" />
          </ui-select>
          <ui-select v-model="scope.checkers" multiple clearable placeholder="全部已启用检查项">
            <ui-option v-for="c in checkers" :key="c.id" :value="c.id" :label="c.name" />
          </ui-select>
        </div>
        <div class="inspection-toolbar-actions">
          <ui-button
            v-permission="'POST /api/v1/ai/health-inspection/pdf'"
            v-if="report"
            :disabled="inspectionRunning"
            :loading="downloading"
            @click="downloadPDF"
            >下载文档</ui-button
          ><ui-button
            v-permission="'POST /api/v1/ai/health-inspection/run'"
            type="primary"
            :disabled="inspectionRunning"
            :loading="loading"
            @click="run"
            >{{ inspectionRunning ? '巡检进行中' : progress?.status === 'interrupted' ? '恢复巡检' : '立即巡检' }}</ui-button
          >
        </div>
      </div>
      <div v-if="history.length || scheduleSummary" class="inspection-history-row filter-panel__row--divider">
        <template v-if="history.length">
          <ui-select
            :model-value="report?.reportId"
            class="inspection-history-select"
            filterable
            placeholder="选择历史报告"
            :disabled="inspectionRunning"
            @change="id => loadReportPage(1, id)"
          >
            <ui-option
              v-for="h in history"
              :key="h.reportId"
              :value="h.reportId"
              :label="`[${triggerSourceLabel(h)}] ` + formatTime(h.generatedAt) + ' · ' + scopeLabel(h.scope)"
            />
          </ui-select>
          <ui-select v-model="compareId" class="inspection-history-select" clearable placeholder="选择对比报告">
            <ui-option
              v-for="h in history.filter(h => h.reportId !== report?.reportId)"
              :key="h.reportId"
              :value="h.reportId"
              :label="`[${triggerSourceLabel(h)}] ` + formatTime(h.generatedAt) + ' · ' + scopeLabel(h.scope)"
            />
          </ui-select>
          <div class="inspection-history-pager">
            <ui-button size="small" :disabled="historyPage === 1 || historyLoading" @click="loadHistory(historyPage - 1)">上一页</ui-button>
            <ui-button size="small" :disabled="!hasMore || historyLoading" @click="loadHistory(historyPage + 1)">下一页</ui-button>
          </div>
        </template>
        <ui-tag v-if="scheduleSummary" type="info" size="small" class="inspection-schedule-tag">{{ scheduleSummary }}</ui-tag>
      </div>
    </section>
    <ui-alert v-if="error" class="top-gap" :title="error" type="error" :closable="false" show-icon />

    <ui-card
      v-if="progress && (progress.status === 'running' || progress.status === 'failed' || progress.status === 'interrupted')"
      shadow="never"
      class="surface-card inspection-progress top-gap"
    >
      <div class="inspection-progress-heading">
        <div>
          <strong>{{ progress.message }}</strong
          ><small v-if="progress.status === 'running'">任务在后台继续执行，切换页面后会自动恢复</small>
        </div>
        <strong>{{ progress.status === 'running' ? '预计 ' : '' }}{{ progressPercentage }}%</strong>
      </div>
      <ui-progress :percentage="progressPercentage" :status="progressStatus" :stroke-width="10" :show-text="false" />
      <div class="inspection-progress-meta">
        <span v-if="progress.status === 'running'">预计剩余 {{ formatRemaining(progress.estimatedRemainingMs) }}</span
        ><span v-else-if="progress.status === 'failed'">请检查模型服务和设备数据后重试</span
        ><span v-else-if="progress.status === 'interrupted'">恢复后继续原巡检任务</span>
        <span v-if="progress.updatedAt">更新时间：{{ formatTime(progress.updatedAt) }}</span>
      </div>
    </ui-card>

    <ui-card shadow="never" class="surface-card top-gap">
      <ui-skeleton v-if="loading && !report" :rows="5" animated />
      <template v-else-if="report">
        <div class="inspection-report-head">
          <div class="inspection-report-meta">
            <ui-tag :type="report.triggerSource === 'scheduled' ? 'info' : 'default'" size="small">{{
              report.triggerSource === 'scheduled' ? '定时巡检' : '手动巡检'
            }}</ui-tag>
            <strong>{{ formatTime(report.generatedAt) }}</strong>
            <span>{{ scopeLabel(report.scope) }}</span>
          </div>
          <div class="inspection-scope">
            <span
              v-for="c in report.checks"
              :key="c.id"
              :class="{ 'is-hit': c.status === 'failed' || c.count > 0 }"
              >{{ c.name }} · {{ c.status === 'failed' ? c.error : c.count + ' 项' }}</span
            >
          </div>
        </div>
        <div v-if="comparison" class="inspection-scope inspection-compare-bar">
          <span>对比 {{ formatTime(comparison.generatedAt) }} · {{ scopeLabel(comparison.scope) }}</span>
          <span
            v-for="(name, key) in { total: '设备', critical: '高风险', attention: '需关注', offline: '离线', activeAlarms: '活动告警' }"
            :key="key"
            >{{ name }} {{ comparison.counts?.[key] || 0 }} → {{ counts[key] || 0 }}</span
          >
          <small v-if="JSON.stringify(report.scope) !== JSON.stringify(comparison.scope)">两份报告巡检范围或检查项不同</small>
        </div>
        <div v-if="history.length >= 2" class="inspection-trend top-gap" aria-label="巡检健康趋势">
          <div class="inspection-trend-head">
            <strong>巡检健康趋势（近 {{ Math.min(history.length, 10) }} 次）</strong>
            <small>点击任意柱条可切换查看对应历史报告</small>
          </div>
          <div class="inspection-trend-bars">
            <button
              v-for="h in [...history].slice(0, 10).reverse()"
              :key="h.reportId"
              type="button"
              class="trend-col"
              :class="{ active: h.reportId === report?.reportId }"
              :title="`${formatTime(h.generatedAt)} · 正常 ${h.counts?.healthy || 0} / 关注 ${h.counts?.attention || 0} / 高风险 ${h.counts?.critical || 0} / 离线 ${h.counts?.offline || 0}`"
              @click="loadReportPage(1, h.reportId)"
            >
              <span class="trend-bar-track">
                <span
                  class="trend-bar-healthy"
                  :style="{
                    height: `${h.counts?.total ? Math.round(((h.counts?.healthy || 0) / h.counts.total) * 100) : 0}%`
                  }"
                />
                <span
                  v-if="(h.counts?.critical || 0) > 0"
                  class="trend-bar-risk"
                  :style="{
                    height: `${Math.min(100, Math.round(((h.counts?.critical || 0) / (h.counts?.total || 1)) * 100))}%`
                  }"
                />
              </span>
              <small class="trend-pct"
                >{{ h.counts?.total ? Math.round(((h.counts?.healthy || 0) / h.counts.total) * 100) : 0 }}%</small
              >
              <small class="trend-date">{{ formatTime(h.generatedAt).slice(5, 10) }}</small>
            </button>
          </div>
        </div>
        <div class="inspection-counts top-gap">
          <button type="button" class="count-tile" :class="{ 'is-active': !findingSeverity }" @click="findingSeverity = ''">
            <span>设备总数</span><strong>{{ counts.total || 0 }}</strong>
          </button>
          <button
            type="button"
            class="count-tile healthy"
            :class="{ 'is-active': findingSeverity === 'INFO' }"
            @click="findingSeverity = findingSeverity === 'INFO' ? '' : 'INFO'"
          >
            <span>状态正常</span><strong>{{ counts.healthy || 0 }}</strong>
          </button>
          <button
            type="button"
            class="count-tile attention"
            :class="{ 'is-active': findingSeverity === 'MEDIUM' }"
            @click="findingSeverity = findingSeverity === 'MEDIUM' ? '' : 'MEDIUM'"
          >
            <span>需关注</span><strong>{{ counts.attention || 0 }}</strong>
          </button>
          <button
            type="button"
            class="count-tile critical"
            :class="{ 'is-active': findingSeverity === 'HIGH' }"
            @click="findingSeverity = findingSeverity === 'HIGH' ? '' : 'HIGH'"
          >
            <span>高风险</span><strong>{{ counts.critical || 0 }}</strong>
          </button>
          <div class="count-tile offline">
            <span>离线/疑似离线</span><strong>{{ counts.offline || 0 }}</strong>
          </div>
          <div class="count-tile" :class="{ alarm: (counts.activeAlarms || 0) > 0 }">
            <span>活动告警</span><strong>{{ counts.activeAlarms || 0 }}</strong>
          </div>
        </div>
        <ui-card v-if="report.aiAdvice" shadow="never" class="inner-card top-gap"
          ><template #header><strong>智能巡检建议</strong></template
          ><MarkdownContent class="report-text" :source="report.aiAdvice"
        /></ui-card>
        <ui-alert
          v-for="warning in report.warnings || []"
          :key="warning"
          class="top-gap"
          :title="warning"
          type="warning"
          :closable="false"
        />
      </template>
      <div v-else class="inspection-empty">
        <strong>尚无巡检结果</strong>
        <p>点击上方“立即巡检”开始检查，结果会显示在这里。</p>
      </div>
    </ui-card>

    <DataTableCard
      v-if="report"
      class="top-gap"
      :title="
        findingSeverity || findingKeyword.trim()
          ? `设备巡检明细 · 筛选 ${filteredReportItems.length} / ${(report.items || []).length} 条`
          : '设备巡检明细'
      "
      :error="pageError"
      :page="page"
      :page-size="pageSize"
      :page-sizes="[10, 20, 50, 100]"
      :total="report.totalItems || 0"
      @retry="loadReportPage()"
      @update:page="loadReportPage"
      @update:page-size="
        value => {
          pageSize = value
          loadReportPage(1)
        }
      "
    >
      <div class="findings-filter-bar">
        <ui-select v-model="findingSeverity" class="findings-severity-select" clearable placeholder="全部等级" aria-label="按等级筛选巡检明细">
          <ui-option v-for="opt in severityFilterOptions" :key="opt.value" :value="opt.value" :label="opt.label" />
        </ui-select>
        <ui-input
          v-model="findingKeyword"
          class="findings-keyword-input"
          clearable
          maxlength="128"
          placeholder="搜索设备名称、编号或隐患结论"
          aria-label="搜索巡检明细"
        >
          <template #prefix><Search /></template>
        </ui-input>
      </div>
      <ui-table
        v-loading="pageLoading"
        :data="filteredReportItems"
        stripe
        :empty-text="findingSeverity || findingKeyword.trim() ? '当前页没有符合筛选条件的巡检明细' : '暂无巡检明细'"
        ><ui-table-column label="设备" min-width="190"
          ><template #default="{ row }"
            ><b>{{ row.deviceName || row.deviceId }}</b
            ><small class="subline">{{ row.deviceId }} · {{ row.productId }}</small></template
          ></ui-table-column
        ><ui-table-column label="业务状态" width="130"
          ><template #default="{ row }"
            ><ui-tag :type="tagType(row.businessStatus)" round>{{
              label(businessStatuses, row.businessStatus, row.businessStatus)
            }}</ui-tag></template
          ></ui-table-column
        ><ui-table-column label="最近上报" min-width="170"
          ><template #default="{ row }">{{ formatTime(row.lastSeenAt) }}</template></ui-table-column
        ><ui-table-column label="活动告警" width="100"
          ><template #default="{ row }">{{ row.activeAlarmCount }}</template></ui-table-column
        ><ui-table-column label="巡检结论" min-width="280"
          ><template #default="{ row }"
            ><ui-tag
              :type="tagType(row.severity)"
              :class="{ 'tag-critical': String(row.severity || '').toUpperCase() === 'CRITICAL' }"
              size="small"
              round
              >{{ label(inspectionSeverities, String(row.severity || '').toUpperCase(), '未分级') }}</ui-tag
            ><ui-tag v-if="cascadeEvidence(row)" type="warning" size="small" round class="cascade-badge">{{
              cascadeEvidence(row).badge
            }}</ui-tag
            ><small v-if="cascadeEvidence(row)?.note" class="subline">{{ cascadeEvidence(row).note }}</small
            ><small v-if="row.repeatedFindings?.length" class="subline"
              >与上次巡检重复 {{ row.repeatedFindings.length }} 项 · {{ row.repeatedFindings.join('；') }}</small
            ><span class="inspection-findings">{{ (row.findings || []).join('；') }}</span></template
          ></ui-table-column
        ><ui-table-column label="隐患整改" width="220" fixed="right">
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
                  <template v-if="statusOf(row) === 'rechecked'"
                    ><ui-button size="small" plain type="primary" @click="startAction(row, 'resolved')">确认消除</ui-button>
                    <ui-button size="small" @click="startAction(row, 'processing')">继续处理</ui-button></template
                  >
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
        </ui-table-column></ui-table
      >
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
      <p>{{ actionRow?.deviceName || actionRow?.deviceId }}</p>
      <ui-input v-model="actionNote" type="textarea" :rows="4" maxlength="500" placeholder="填写处理措施、复查结果或消除依据" />
      <template #footer
        ><ui-button @click="actionRow = null">取消</ui-button>
        <ui-button type="primary" :loading="saving" :disabled="!actionNote.trim()" @click="submitAction"
          >保存</ui-button
        ></template
      >
    </ui-dialog>
  </div>
</template>

<style scoped>
.inspection-toolbar-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 10px 14px;
}
.inspection-filters {
  flex: 1 1 560px;
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(170px, 100%), 1fr));
  gap: 10px;
  min-width: 0;
}
.inspection-filters > * {
  min-width: 0;
}
.inspection-toolbar-actions {
  display: flex;
  align-items: center;
  flex: none;
  gap: 8px;
  margin-left: auto;
}
.inspection-history-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}
.inspection-history-select {
  width: 280px;
  max-width: 100%;
}
.inspection-history-pager {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.inspection-schedule-tag {
  margin-left: auto;
}
.inspection-report-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 10px 16px;
}
.inspection-report-meta {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  margin: 0;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
.inspection-report-meta strong {
  color: var(--text-strong);
}
.inspection-compare-bar {
  margin-top: 10px;
  padding-top: 10px;
  border-top: 1px solid var(--border);
}
.inspection-scope .is-hit {
  color: var(--primary-text);
  background: var(--primary-soft);
  border-color: var(--primary-border);
}
.inspection-counts {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 10px;
}
.count-tile {
  display: grid;
  align-content: space-between;
  min-height: 82px;
  padding: 12px 14px;
  text-align: left;
  background: var(--surface-inset);
  border: 1px solid var(--border-strong);
  border-left: 3px solid var(--border-hover);
  border-radius: var(--radius-lg);
  color: var(--text);
  transition:
    border-color 0.15s ease,
    box-shadow 0.15s ease;
}
button.count-tile {
  cursor: pointer;
}
button.count-tile:hover {
  border-color: var(--primary-border);
}
button.count-tile.is-active {
  border-color: var(--primary);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--primary) 24%, transparent);
}
.inspection-counts span {
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
}
.inspection-counts strong {
  color: var(--text-strong);
  font-size: 25px;
  line-height: 1;
}
.inspection-counts .healthy {
  border-color: var(--success-border);
  border-left-color: var(--success);
}
.inspection-counts .healthy strong {
  color: var(--success-text);
}
.inspection-counts .attention {
  border-color: var(--warning-border);
  border-left-color: var(--warning);
}
.inspection-counts .attention strong {
  color: var(--warning-text);
}
.inspection-counts .critical {
  border-color: var(--danger-border);
  border-left-color: var(--danger);
}
.inspection-counts .critical strong {
  color: var(--danger-text);
}
.inspection-counts .offline {
  border-color: var(--offline-border);
  border-left-color: var(--offline);
}
.inspection-counts .offline strong {
  color: var(--offline-text);
}
.inspection-counts .alarm {
  border-color: var(--flame-border);
  border-left-color: var(--flame);
}
.inspection-counts .alarm strong {
  color: var(--flame-text);
}
.top-gap-sm {
  margin-top: var(--space-3);
}
.inspection-findings {
  margin-left: var(--space-2);
}
.report-text {
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  line-height: 1.75;
  white-space: pre-wrap;
}
@media (max-width: 767px) {
  .inspection-counts {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
.inspection-page {
  min-width: 0;
}
.inspection-hero {
  box-sizing: border-box;
  width: 100%;
  min-width: 0;
  padding: 16px 20px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 20px;
  background: var(--surface);
  border: 1px solid var(--border);
  border-left: 4px solid var(--primary);
  border-radius: 10px;
}
.inspection-hero-copy {
  min-width: 0;
}
.inspection-scope {
  display: flex;
  flex-wrap: wrap;
  gap: 7px;
}
.inspection-scope span {
  padding: 3px 9px;
  color: var(--text-secondary);
  background: var(--surface-inset);
  border: 1px solid var(--border);
  border-radius: 5px;
  font-size: 12px;
}
.inspection-hero-side {
  flex: none;
  display: grid;
  justify-items: end;
  gap: 10px;
}
.inspection-hero-side > small,
.inspection-schedule-meta small {
  color: var(--text-muted);
  font-size: 12px;
}
.inspection-hero-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
.inspection-hero-actions :deep(.ui-button) {
  min-width: 112px;
}
.inspection-hero-actions :deep(.ui-button--primary) {
  min-width: 132px;
  height: 38px;
}
.inspection-empty {
  min-height: 122px;
  display: grid;
  align-content: center;
  justify-items: center;
  gap: 6px;
  text-align: center;
}
.inspection-empty strong {
  color: var(--text-strong);
  font-size: 14px;
}
.inspection-empty p {
  margin: 0;
  color: var(--text-muted);
  font-size: 13px;
  line-height: 1.5;
}
.inspection-progress {
  border-color: var(--info-border);
  background: var(--surface);
}
.inspection-progress-heading {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  margin-bottom: 12px;
}
.inspection-progress-heading > div {
  display: grid;
  gap: 4px;
}
.inspection-progress-heading strong {
  color: var(--primary-text);
  font-size: 14px;
}
.inspection-progress-heading > strong {
  font-size: 20px;
}
.inspection-progress-heading small,
.inspection-progress-meta {
  color: var(--text-secondary);
  font-size: 12px;
  line-height: 1.5;
}
.inspection-progress-meta {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  margin-top: 8px;
}
.inspection-findings {
  display: inline-block;
  margin-left: 8px;
  color: var(--text);
  line-height: 1.6;
}
@media (max-width: 760px) {
  .inspection-hero {
    align-items: stretch;
    flex-direction: column;
    gap: 18px;
    padding: 17px;
  }
  .inspection-hero-side {
    justify-items: stretch;
  }
  .inspection-hero-actions :deep(.ui-button) {
    flex: 1;
    min-width: 0;
  }
}
.inspection-trend {
  padding: var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  background: var(--surface-inset);
}
.inspection-trend-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  margin-bottom: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.inspection-trend-head strong {
  color: var(--text-strong);
  font-size: var(--font-size-sm);
}
.inspection-trend-bars {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(46px, 1fr));
  gap: 8px;
  align-items: end;
}
.trend-col {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  padding: 6px 4px;
  border: 1px solid transparent;
  border-radius: var(--radius-md);
  background: transparent;
  cursor: pointer;
}
.trend-col.active,
.trend-col:hover {
  border-color: var(--primary);
  background: var(--surface);
}
.trend-bar-track {
  position: relative;
  width: 20px;
  height: 54px;
  border-radius: 4px;
  background: var(--track-bg);
  overflow: hidden;
  display: flex;
  align-items: flex-end;
}
.trend-bar-healthy {
  width: 100%;
  background: var(--success);
}
.trend-bar-risk {
  position: absolute;
  top: 0;
  left: 0;
  width: 100%;
  background: var(--danger);
}
.trend-pct,
.trend-date {
  font-size: 11px;
  color: var(--text-muted);
}
.findings-filter-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4) var(--space-2);
}
.findings-severity-select {
  flex: 0 0 150px;
  width: 150px;
  max-width: 150px;
}
.findings-keyword-input {
  flex: 0 1 280px;
  width: 280px;
  max-width: 280px;
}
.remediation-cell {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.remediation-cell__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.remediation-cell__actions {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}
.remediation-history {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.remediation-history summary {
  cursor: pointer;
  color: var(--text-secondary);
}
.remediation-history p {
  margin: 4px 0 0;
  line-height: 1.45;
  overflow-wrap: anywhere;
}
.remediation-empty {
  color: var(--text-subtle);
}
.cascade-badge {
  margin-left: var(--space-1);
}
.inspection-schedule-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-2);
}
.inspection-report-meta {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin: 0 0 var(--space-3);
}
@media (max-width: 560px) {
  .findings-severity-select,
  .findings-keyword-input {
    width: 100%;
  }
  .inspection-progress-meta {
    display: grid;
    gap: 2px;
  }
}
</style>
