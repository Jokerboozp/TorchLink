<script setup>
// 页面统一接收父级导航事件，避免多根节点透传监听器警告。
defineEmits(['navigate'])
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { RefreshCw } from '@lucide/vue'
import { UiMessage, UiMessageBox } from '../ui/feedback.js'
import { download, formatTime, session } from '../api'
import { can } from '../permissions'
import { opsErrorText, opsGet, opsSend } from '../ops/opsApi'
import {
  boundText,
  buildPlan,
  classText,
  defaultForm,
  formProblems,
  historyCleanupHasTargets,
  historyCleanupRunning,
  historyCleanupStatusText,
  historyCleanupWarnings,
  isFinished,
  loadDraft,
  phaseSummary,
  pollDelay,
  presetDefaults,
  presetText,
  reportFormats,
  runStatusText,
  saveDraft,
  statusTone,
  verdictText,
  windowProgress
} from '../ops/capacity'
import CapacityHistoryCleanupPanel from '../components/ops/CapacityHistoryCleanupPanel.vue'
import CapacityPlanEditor from '../components/ops/CapacityPlanEditor.vue'
import DataTableCard from '../components/layout/DataTableCard.vue'
import RowActions from '../components/layout/RowActions.vue'
import StatusDot from '../components/layout/StatusDot.vue'
import { confirmed } from '../deleteAction'

const draftStorage = typeof window !== 'undefined' ? window.sessionStorage : null
const draft = loadDraft(draftStorage, session)
const moduleStatus = ref(null)
const environments = ref([])
const environment = ref(draft?.environment || '')
const form = reactive(draft?.form || defaultForm('quick'))
// 高级模式直接编辑计划 YAML；进入时以当前表单生成的计划为起点。
const advanced = ref(draft?.advanced || false)
const planText = ref(draft?.planText || '')
const problems = computed(() => formProblems(form))
const plan = computed(() => (advanced.value ? planText.value : buildPlan(form)))
const check = ref(null)
const runs = ref([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
// 运行与清理状态以控制服务为准，离开页面再回来也能看到。
const activeRunId = ref('')
const cleaningRunId = ref('')
const historyCleaning = ref(false)
const loading = ref(false)
const busy = ref('')
const notConfigured = ref('')
const loadError = ref('')
const detail = ref(null)
const now = ref(Date.now())
const historyJob = ref(null)
const historyPreview = ref(null)
const historyDialog = ref(false)
const historyLoading = ref(false)
const historyError = ref('')
const historyPending = ref(false)
const historyRunning = computed(() => historyPending.value || historyCleanupRunning(historyJob.value))
const cleanupBlocked = computed(() => historyCleaning.value || historyRunning.value)
const historyReady = ref(false)
let timer = null
let historyTimer = null
let historyVersion = 0
let historyActionVersion = 0
let loadVersion = 0
let disposed = false

const canRun = computed(() => can('POST /api/v1/ops/capacity/runs'))
const canValidate = computed(() => can('POST /api/v1/ops/capacity/plans/validate'))
const canCleanup = computed(() => can('DELETE /api/v1/ops/capacity/runs/:id'))
const selectedEnv = computed(() => environments.value.find(env => env.name === environment.value))
// 容量测试模块只有“本平台”一个环境时不需要选择。
const selfOnly = computed(() => environments.value.length === 1 && environments.value[0].name === 'self')
const moduleOff = computed(() => moduleStatus.value?.enabled === false)
const historyIdentity = () => `${session.tenant}:${session.user}:${session.accessVersion || ''}:${environment.value}`
const historyAvailable = computed(
  () =>
    canCleanup.value && !moduleOff.value && !notConfigured.value && moduleStatus.value?.reachable !== false && Boolean(environment.value)
)

function scheduleHistory() {
  clearTimeout(historyTimer)
  if (!disposed && cleanupBlocked.value && historyAvailable.value) historyTimer = setTimeout(() => loadHistoryStatus(true), 3000)
}

function updateHistoryJob(job) {
  const previous = historyJob.value
  historyJob.value = job
  if (job?.id) historyPending.value = false
  if (previous?.id === job?.id && historyCleanupRunning(previous) && !historyCleanupRunning(job)) {
    if (job.status === 'SUCCEEDED' && !job.error && !historyCleanupWarnings(job).length) UiMessage.success('测试数据已清理')
    else if (job.status === 'FAILED' || job.status === 'PARTIAL') UiMessage.warning(job.error || historyCleanupStatusText[job.status])
  }
}

async function loadHistoryStatus(silent = false) {
  if (!historyAvailable.value || disposed) return
  const version = ++historyVersion,
    identity = historyIdentity()
  if (!silent) historyLoading.value = true
  try {
    const data = await opsGet('/api/v1/ops/capacity/cleanup/status', { environment: environment.value })
    if (disposed || version !== historyVersion || identity !== historyIdentity() || !canCleanup.value) return
    if (
      !Object.hasOwn(data, 'job') ||
      (!data.job && historyRunning.value) ||
      (data.job && (!data.job.id || !historyCleanupStatusText[data.job.status]))
    )
      throw new Error('后台未返回有效清理结果，请刷新确认；尚不能判定清理完成。')
    updateHistoryJob(data.job)
    historyReady.value = true
    historyError.value = ''
  } catch (error) {
    if (!disposed && version === historyVersion && identity === historyIdentity()) historyError.value = opsErrorText(error)
  } finally {
    if (version === historyVersion) historyLoading.value = false
    scheduleHistory()
  }
}

async function refreshHistoryCleanup() {
  await loadStatus()
  await loadHistoryStatus()
}

async function previewHistoryCleanup() {
  if (!historyAvailable.value || cleanupBlocked.value || busy.value || disposed) return
  const version = ++historyActionVersion,
    identity = historyIdentity()
  busy.value = 'history-preview'
  historyError.value = ''
  try {
    const data = await opsGet('/api/v1/ops/capacity/cleanup', { environment: environment.value })
    if (disposed || version !== historyActionVersion || identity !== historyIdentity() || !canCleanup.value) return
    if (data.job && (!data.job.id || !historyCleanupStatusText[data.job.status])) throw new Error('后台未返回有效清理状态，请刷新确认。')
    if (data.job) updateHistoryJob(data.job)
    if (historyRunning.value) return
    if (!data.preview) throw new Error('未取得清理预览，请重新加载。')
    historyPreview.value = data.preview
    historyDialog.value = true
  } catch (error) {
    if (!disposed && version === historyActionVersion && identity === historyIdentity()) historyError.value = opsErrorText(error)
  } finally {
    if (version === historyActionVersion) busy.value = ''
    scheduleHistory()
  }
}

async function confirmHistoryCleanup() {
  if (
    !historyAvailable.value ||
    cleanupBlocked.value ||
    activeRunId.value ||
    cleaningRunId.value ||
    busy.value ||
    !historyDialog.value ||
    !historyCleanupHasTargets(historyPreview.value) ||
    disposed
  )
    return
  const version = ++historyActionVersion,
    identity = historyIdentity()
  busy.value = 'history-start'
  historyError.value = ''
  try {
    const data = await opsSend('POST', '/api/v1/ops/capacity/cleanup', { environment: environment.value })
    if (disposed || version !== historyActionVersion || identity !== historyIdentity() || !canCleanup.value) return
    historyDialog.value = false
    historyPreview.value = null
    if (data.job?.id && historyCleanupStatusText[data.job.status]) updateHistoryJob(data.job)
    else {
      historyJob.value = null
      historyPending.value = true
      historyError.value = '后台已受理，但未返回任务状态；请刷新确认，尚不能判定清理完成。'
    }
    if (historyRunning.value) UiMessage.info('已提交清理，可离开页面；完成情况以后台结果为准')
    await Promise.all([loadHistoryStatus(true), loadRuns(true)])
  } catch (error) {
    if (!disposed && version === historyActionVersion && identity === historyIdentity()) {
      historyError.value = error?.status === 409 ? '有测试或清理正在进行，或测试数据仍被引用，请稍后重新预览。' : opsErrorText(error)
      if (error?.status === 409) historyPreview.value = null
    }
  } finally {
    if (version === historyActionVersion) busy.value = ''
    scheduleHistory()
  }
}

watch(
  () => [environment.value, canCleanup.value, session.tenant, session.user, session.accessVersion],
  () => {
    historyVersion++
    historyActionVersion++
    clearTimeout(historyTimer)
    historyJob.value = null
    historyPreview.value = null
    historyDialog.value = false
    historyReady.value = false
    historyLoading.value = false
    historyError.value = ''
    historyPending.value = false
    if (busy.value.startsWith('history-')) busy.value = ''
    loadHistoryStatus()
  }
)
watch(historyCleaning, () => {
  if (historyAvailable.value) loadHistoryStatus(true)
})

function choosePreset(preset) {
  Object.assign(form, presetDefaults[preset])
}
watch(advanced, on => {
  if (on) planText.value = buildPlan(form)
})
watch(
  () => [JSON.stringify(form), planText.value, advanced.value],
  () => {
    check.value = null
  }
)
watch(
  () => [JSON.stringify(form), planText.value, advanced.value, environment.value],
  () => {
    saveDraft(draftStorage, session, {
      form: { ...form },
      advanced: advanced.value,
      planText: planText.value,
      environment: environment.value
    })
  }
)

async function loadStatus() {
  try {
    moduleStatus.value = await opsGet('/api/v1/ops/capacity/status')
  } catch (error) {
    moduleStatus.value = null
    if (error?.status !== 403) UiMessage.error(opsErrorText(error))
  }
}

function schedule() {
  clearTimeout(timer)
  if (disposed) return
  const delay = pollDelay(runs.value, Boolean(activeRunId.value || cleaningRunId.value || cleanupBlocked.value))
  if (delay)
    timer = setTimeout(() => {
      now.value = Date.now()
      loadRuns(true)
    }, delay)
}

function handleError(error) {
  if (error?.code === 'CAPACITY_NOT_CONFIGURED') {
    notConfigured.value = error.originalMessage || error.message
    return
  }
  UiMessage.error(opsErrorText(error))
}

async function loadEnvironments() {
  try {
    const data = await opsGet('/api/v1/ops/capacity/environments')
    environments.value = data.items || []
    if (!environments.value.some(env => env.name === environment.value && !env.error))
      environment.value = environments.value.find(env => !env.error)?.name || ''
  } catch (error) {
    handleError(error)
  }
}

async function loadRuns(silent = false) {
  const version = ++loadVersion
  if (!silent) loading.value = true
  try {
    const data = await opsGet('/api/v1/ops/capacity/runs', { page: page.value, pageSize: pageSize.value })
    if (version !== loadVersion) return
    const cleaned = cleaningRunId.value
    runs.value = data.items || []
    total.value = data.total || 0
    activeRunId.value = data.activeRunId || ''
    cleaningRunId.value = data.cleaningRunId || ''
    historyCleaning.value = data.cleaningAll === true
    loadError.value = ''
    if (cleaned && !cleaningRunId.value) cleanupFinished(cleaned)
    // 清理后当前页可能已空，回到最后一个有数据的页。
    if (!runs.value.length && page.value > 1 && total.value > 0) {
      page.value = Math.ceil(total.value / pageSize.value)
      return loadRuns(silent)
    }
    if (detail.value) detail.value = runs.value.find(run => run.runId === detail.value.runId) || detail.value
  } catch (error) {
    if (version !== loadVersion) return
    if (error?.code === 'CAPACITY_NOT_CONFIGURED') notConfigured.value = error.originalMessage || error.message
    else loadError.value = opsErrorText(error)
  } finally {
    if (version === loadVersion) loading.value = false
    schedule()
  }
}

async function validate() {
  if (!environment.value) return UiMessage.warning('请先选择测试环境')
  if (!advanced.value && problems.value.length) return UiMessage.warning(problems.value[0])
  busy.value = 'validate'
  try {
    check.value = await opsSend('POST', '/api/v1/ops/capacity/plans/validate', { environment: environment.value, plan: plan.value })
    if (check.value.valid) UiMessage.success('计划校验通过')
  } catch (error) {
    handleError(error)
  } finally {
    busy.value = ''
  }
}

async function start() {
  if (cleanupBlocked.value) return
  if (!environment.value) return UiMessage.warning('请先选择测试环境')
  if (!advanced.value && problems.value.length) return UiMessage.warning(problems.value[0])
  try {
    const where = selfOnly.value ? '本平台' : `环境“${environment.value}”`
    await UiMessageBox.confirm(
      `将在${where}上施加真实负载，并以你的账号自动准备测试产品、测试规则与测试设备；测试期间平台性能会受影响。是否开始？`,
      '启动容量测试',
      { type: 'warning', confirmButtonText: '开始测试', cancelButtonText: '取消' }
    )
  } catch {
    return
  }
  busy.value = 'start'
  try {
    const data = await opsSend('POST', '/api/v1/ops/capacity/runs', { environment: environment.value, plan: plan.value })
    UiMessage.success(`已启动 ${data.runId}`)
    check.value = null
    await loadRuns()
  } catch (error) {
    if (error?.status === 422 && error.details?.errors) check.value = { valid: false, errors: error.details.errors }
    else handleError(error)
  } finally {
    busy.value = ''
  }
}

async function stop(run, force) {
  const text = force ? '强制停止会跳过排空，未完成的消息只能记为未知。' : '将停止新负载，完成已发送消息的排空与核对后生成报告。'
  if (
    !(await confirmed(`${text}是否停止 ${run.runId}？`, force ? '强制停止' : '停止测试', {
      type: 'warning',
      confirmButtonText: '停止',
      cancelButtonText: '取消'
    }))
  )
    return
  busy.value = `stop:${run.runId}`
  try {
    await opsSend('POST', `/api/v1/ops/capacity/runs/${encodeURIComponent(run.runId)}/stop`, { force })
    UiMessage.success('已请求停止，报告生成后状态会更新')
    await loadRuns(true)
  } catch (error) {
    handleError(error)
  } finally {
    busy.value = ''
  }
}

async function downloadReport(run, format) {
  busy.value = `report:${run.runId}:${format.value}`
  try {
    await download(`/api/v1/ops/capacity/runs/${encodeURIComponent(run.runId)}/report?format=${format.value}`, `${run.runId}.${format.ext}`)
  } catch (error) {
    handleError(error)
  } finally {
    busy.value = ''
  }
}

function changePage(value) {
  page.value = value
  loadRuns()
}

function changePageSize(value) {
  pageSize.value = value
  page.value = 1
  loadRuns()
}

// 清理结束后按运行记录判断结果：记录已删除即成功，仍在则显示失败原因。
async function cleanupFinished(runId) {
  try {
    const run = await opsGet(`/api/v1/ops/capacity/runs/${encodeURIComponent(runId)}`)
    if (run.cleanupError) UiMessage.error(`${runId} 清理未完成，已保留运行记录，可重试：${run.cleanupError}`)
  } catch (error) {
    if (error?.status !== 404) return
    if (detail.value?.runId === runId) detail.value = null
    UiMessage.success(`${runId} 已删除`)
  }
}

async function cleanupRun(run) {
  if (
    !canCleanup.value ||
    cleanupBlocked.value ||
    run.active ||
    !isFinished(run.status) ||
    activeRunId.value ||
    cleaningRunId.value ||
    busy.value
  )
    return
  busy.value = `cleanup:${run.runId}`
  try {
    const preview = await opsGet(`/api/v1/ops/capacity/runs/${encodeURIComponent(run.runId)}/cleanup`)
    const lines = [
      `将删除运行 ${run.runId} 的报告与记录、本次运行创建的业务任务和文档，以及 ${preview.devices} 个仅本次使用的测试设备及其全部报文、告警和状态。`,
      preview.sharedDevices ? `${preview.sharedDevices} 个设备仍供其他运行使用，将保留。` : '',
      ...(preview.warnings || []),
      '删除后无法恢复，请先下载需要保留的报告。'
    ]
    if (
      !(await confirmed(lines.filter(Boolean).join('\n'), '删除测试运行', {
        type: 'warning',
        confirmButtonText: '确认删除',
        cancelButtonText: '取消'
      }))
    )
      return
    await opsSend('DELETE', `/api/v1/ops/capacity/runs/${encodeURIComponent(run.runId)}`, {})
    cleaningRunId.value = run.runId
    UiMessage.success('已开始删除，可离开本页；完成后该记录会自动移除')
    await loadRuns(true)
  } catch (error) {
    handleError(error)
  } finally {
    busy.value = ''
  }
}

function rowActions(run) {
  const active = run.active || !isFinished(run.status)
  const actions = [
    {
      key: 'detail',
      label: '详情',
      onClick: () => {
        detail.value = run
      }
    }
  ]
  actions.push({
    key: 'stop',
    label: '停止',
    permission: 'POST /api/v1/ops/capacity/runs/:id/stop',
    hidden: !active || run.status === 'CANCELLING',
    loading: busy.value === `stop:${run.runId}`,
    onClick: () => stop(run, false)
  })
  actions.push({
    key: 'force',
    label: '强制停止',
    type: 'danger',
    permission: 'POST /api/v1/ops/capacity/runs/:id/stop',
    hidden: !active,
    onClick: () => stop(run, true)
  })
  if (run.reports?.includes('html'))
    actions.push({
      key: 'html',
      label: '下载报告',
      permission: 'GET /api/v1/ops/capacity/runs/:id/report',
      loading: busy.value === `report:${run.runId}:html`,
      onClick: () => downloadReport(run, reportFormats[0])
    })
  actions.push({
    key: 'cleanup',
    label: run.cleaning ? '删除中' : run.cleanupError ? '重试删除' : '删除运行',
    type: 'danger',
    permission: 'DELETE /api/v1/ops/capacity/runs/:id',
    hidden: active,
    disabled: Boolean(activeRunId.value || cleaningRunId.value || cleanupBlocked.value || busy.value),
    loading: run.cleaning || busy.value === `cleanup:${run.runId}`,
    onClick: () => cleanupRun(run)
  })
  return actions
}

function stateLabel(run) {
  if (run.cleaning) return '正在删除'
  if (isFinished(run.status) && run.verdict)
    return `${runStatusText[run.status] || run.status} · ${verdictText[run.verdict] || run.verdict}`
  return runStatusText[run.status] || run.status
}

onMounted(async () => {
  await loadStatus()
  if (moduleOff.value) return
  loadEnvironments()
  loadRuns()
  loadHistoryStatus()
})
onBeforeUnmount(() => {
  disposed = true
  loadVersion++
  historyVersion++
  historyActionVersion++
  clearTimeout(timer)
  clearTimeout(historyTimer)
})
</script>

<template>
  <section v-if="moduleOff" class="cap-off">
    <h2>容量测试模块未部署</h2>
    <p>当前环境尚未启用容量测试模块。启用后重启平台，即可在本页选择测试类型运行：</p>
    <ul>
      <li>单机在线部署：<code>bash scripts/capacity-module.sh enable</code>（或部署时加 <code>--capacity on</code>）</li>
      <li>单机离线部署：<code>bash scripts/capacity-module.sh enable --mode offline</code></li>
      <li>
        本地源码：在 <code>.env.local</code> 设置 <code>IOT_OPS_CAPACITY_LOCAL=true</code> 和 <code>IOT_CAPACITY_MODULE=on</code>，重启
        API。
      </li>
      <li>集群部署：<code>bash scripts/cluster-up.sh --name &lt;集群名称&gt; --capacity on</code></li>
    </ul>
    <p class="cap-sub">Windows 使用对应的 .ps1 脚本；关闭时用 disable 或 --capacity off。</p>
  </section>
  <template v-else>
    <ui-alert
      v-if="notConfigured"
      class="cap-gap"
      type="warning"
      title="容量测试服务未配置"
      :description="notConfigured"
      :closable="false"
      show-icon
    />
    <ui-alert
      v-else-if="moduleStatus && !moduleStatus.reachable"
      class="cap-gap"
      type="warning"
      title="容量测试服务暂不可达"
      description="模块已部署但服务未响应，请在部署机查看 capacity 容器状态（scripts/capacity-module.sh status）。"
      :closable="false"
      show-icon
    />

    <CapacityHistoryCleanupPanel
      v-if="canCleanup"
      v-model:history-dialog="historyDialog"
      :environment="environment"
      :history-job="historyJob"
      :history-preview="historyPreview"
      :history-loading="historyLoading"
      :history-error="historyError"
      :history-pending="historyPending"
      :history-running="historyRunning"
      :history-cleaning="historyCleaning"
      :history-ready="historyReady"
      :history-available="historyAvailable"
      :cleanup-blocked="cleanupBlocked"
      :active-run-id="activeRunId"
      :cleaning-run-id="cleaningRunId"
      :busy="busy"
      @refresh="refreshHistoryCleanup"
      @preview="previewHistoryCleanup"
      @confirm="confirmHistoryCleanup"
    />

    <CapacityPlanEditor
      v-model:environment="environment"
      v-model:advanced="advanced"
      v-model:plan-text="planText"
      :self-only="selfOnly"
      :environments="environments"
      :selected-env="selectedEnv"
      :form="form"
      :problems="problems"
      :check="check"
      :not-configured="notConfigured"
      :active-run-id="activeRunId"
      :cleaning-run-id="cleaningRunId"
      :cleanup-blocked="cleanupBlocked"
      :busy="busy"
      :can-validate="canValidate"
      :can-run="canRun"
      :can-cleanup="canCleanup"
      @choose-preset="choosePreset"
      @validate="validate"
      @start="start"
    />

    <DataTableCard
      class="cap-table"
      :error="loadError"
      :page="page"
      :page-size="pageSize"
      :total="total"
      @update:page="changePage"
      @update:page-size="changePageSize"
      @retry="loadRuns()"
    >
      <template #header>
        <h2>运行记录 · {{ total }} 次</h2>
        <ui-button size="small" :loading="loading" @click="loadRuns()"><RefreshCw />刷新</ui-button>
      </template>
      <ui-table v-loading="loading" :data="runs">
        <ui-table-column label="运行" min-width="230"
          ><template #default="{ row }"
            ><code>{{ row.runId }}</code>
            <div class="cap-sub">{{ row.plan || '—' }} · {{ presetText[row.preset] || row.preset || '—' }}</div></template
          ></ui-table-column
        >
        <ui-table-column label="状态" min-width="170"
          ><template #default="{ row }"
            ><StatusDot :tone="row.cleaning ? 'warning' : statusTone(row.status, row.verdict)" :label="stateLabel(row)" />
            <div v-if="row.message" class="cap-sub">{{ row.message }}</div>
            <div v-if="row.cleanupError && !row.cleaning" class="cap-sub cap-sub--danger">清理失败：{{ row.cleanupError }}</div></template
          ></ui-table-column
        >
        <ui-table-column label="当前阶段" min-width="200"
          ><template #default="{ row }">
            <template v-if="!isFinished(row.status) && row.phaseId">
              <div class="cap-sub">{{ row.phaseId }} · {{ boundText(row.targetRate) }}</div>
              <ui-progress
                v-if="windowProgress(row, now) != null"
                :percentage="windowProgress(row, now)"
                :stroke-width="6"
                :show-text="false"
              />
              <div class="cap-sub">测量窗口按实际时间推进</div>
            </template>
            <span v-else
              >已完成 {{ row.completed.length }} 档（通过 {{ phaseSummary(row.completed).passed }}，失败
              {{ phaseSummary(row.completed).failed }}）</span
            >
          </template></ui-table-column
        >
        <ui-table-column label="结论" min-width="220"
          ><template #default="{ row }">
            <template v-if="row.classification"
              >{{ classText[row.classification] || row.classification }}
              <div class="cap-sub">通过 {{ boundText(row.lowerPassedBound) }} · 失败 {{ boundText(row.upperFailedBound) }}</div></template
            >
            <span v-else>—</span>
          </template></ui-table-column
        >
        <ui-table-column label="开始时间" min-width="160"
          ><template #default="{ row }">{{ formatTime(row.startedAt) }}</template></ui-table-column
        >
        <ui-table-column label="操作" fixed="right" width="190" align="right"
          ><template #default="{ row }"><RowActions :actions="rowActions(row)" /></template
        ></ui-table-column>
        <template #empty><ui-empty description="还没有容量测试运行记录" /></template>
      </ui-table>
    </DataTableCard>

    <ui-dialog
      :model-value="Boolean(detail)"
      :title="detail ? `容量测试 · ${detail.runId}` : ''"
      width="min(860px, 94vw)"
      @update:model-value="
        value => {
          if (!value) detail = null
        }
      "
    >
      <template v-if="detail">
        <p class="cap-conclusion">{{ detail.conclusion || (isFinished(detail.status) ? '报告尚未生成' : '运行中，结束后生成结论') }}</p>
        <p v-if="detail.message" class="cap-sub">{{ detail.message }}</p>
        <ui-descriptions :column="2" border>
          <ui-descriptions-item label="状态">{{ stateLabel(detail) }}</ui-descriptions-item>
          <ui-descriptions-item label="搜索结论">{{ classText[detail.classification] || '—' }}</ui-descriptions-item>
          <ui-descriptions-item label="最高通过档">{{ boundText(detail.lowerPassedBound) }}</ui-descriptions-item>
          <ui-descriptions-item label="最低失败档">{{ boundText(detail.upperFailedBound) }}</ui-descriptions-item>
          <ui-descriptions-item label="建议运行值">{{ boundText(detail.recommendedOperatingValue) }}</ui-descriptions-item>
          <ui-descriptions-item label="开始 / 更新"
            >{{ formatTime(detail.startedAt) }} / {{ formatTime(detail.updatedAt) }}</ui-descriptions-item
          >
        </ui-descriptions>
        <ui-table class="cap-gap-top" :data="detail.completed" size="small">
          <ui-table-column prop="phaseId" label="阶段" min-width="180" />
          <ui-table-column label="目标速率" min-width="120"
            ><template #default="{ row }">{{ boundText(row.rate) }}</template></ui-table-column
          >
          <ui-table-column label="结论" min-width="120"
            ><template #default="{ row }">{{ verdictText[row.verdict] || row.verdict }}</template></ui-table-column
          >
          <ui-table-column prop="stopReason" label="原因" min-width="140" />
          <template #empty><ui-empty description="尚无完成的阶段" /></template>
        </ui-table>
        <div v-if="detail.reports?.length && can('GET /api/v1/ops/capacity/runs/:id/report')" class="cap-downloads">
          <ui-button
            v-for="format in reportFormats.filter(item => detail.reports.includes(item.value))"
            :key="format.value"
            size="small"
            :loading="busy === `report:${detail.runId}:${format.value}`"
            @click="downloadReport(detail, format)"
            >{{ format.label }}</ui-button
          >
        </div>
      </template>
      <template #footer><ui-button @click="detail = null">关闭</ui-button></template>
    </ui-dialog>
  </template>
</template>

<style scoped>
.cap-gap {
  margin-bottom: var(--space-4);
}
.cap-gap-top {
  margin-top: var(--space-4);
}
.cap-sub {
  color: var(--text-muted);
  font-size: 12px;
  margin-top: 2px;
}
.cap-sub--danger {
  color: var(--danger-text, #b91c1c);
}
.cap-conclusion {
  margin: 0 0 var(--space-3);
  line-height: 1.6;
}
.cap-off {
  padding: var(--space-5);
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  line-height: 1.7;
}
.cap-off h2 {
  margin: 0 0 var(--space-2);
  font-size: 16px;
}
.cap-off code {
  font-size: 12px;
  overflow-wrap: anywhere;
}
.cap-downloads {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-top: var(--space-4);
}
.cap-table :deep(.data-table-card__header) h2 {
  margin: 0;
  font-size: 15px;
}
</style>
