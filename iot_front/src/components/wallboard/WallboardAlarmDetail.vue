<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { ArrowUpRight, MapPin, Sparkles, X } from '@lucide/vue'
import { api, formatTime } from '../../api'
import { alarmLevel, alarmStatuses, alarmType, dispositionResults, isCritical, rootCauseCategories } from '../../labels'
import { can, permissionState } from '../../permissions'
import { UiMessage } from '../../ui/feedback.js'
import { alarmHeadline, alarmLocationText } from '../../wallboard.js'

const props = defineProps({ alarm: { type: Object, required: true }, verify: Boolean })
const emit = defineEmits(['close', 'updated', 'navigate'])
const dialog = ref(null)
const controller = new AbortController()
const { signal } = controller
const id = encodeURIComponent(props.alarm.alarmId)
const locationText = alarmLocationText(props.alarm)
const headline = alarmHeadline(props.alarm)
const canVerify = computed(() => props.alarm.status !== 'CLOSED' && can('POST /api/v1/alarms/:id/disposition'))
const canClose = computed(() => can('POST /api/v1/alarms/:id/actions'))
const verifying = ref(props.verify && canVerify.value)
const canReadDevice = computed(() => props.alarm.deviceId && can(['menu:devices', 'menu:floorplan']))
const canReadAI = computed(() => permissionState.menuEnabled('ai') && can(['menu:alarms', 'menu:floorplan']))
const canRunAI = computed(() => canReadAI.value && can('menu:alarms') && can('POST /api/v1/ai/alarm-analysis/:alarmId/run'))

const previous = props.alarm.disposition
const verdict = ref(previous?.result)
const form = reactive({
  result: previous?.result || '',
  rootCauseCategory: previous?.rootCauseCategory || '',
  rootCauseDetail: previous?.rootCauseDetail || '',
  notes: previous?.notes || '',
  arrivedAt: previous?.arrivedAt || 0
})
const closeAfterSave = ref(false)
const saving = ref(false)
const saveError = ref('')
const formSnapshot = () => JSON.stringify(form)
let baseline = formSnapshot()
let savedBody = ''

const statusLabel = computed(() => ({ ACTIVE: '待接警', ACKED: '已接警' })[props.alarm.status] || alarmStatuses[props.alarm.status])
const submitLabel = computed(() => {
  if (saving.value) return '保存中…'
  return closeAfterSave.value && canClose.value ? '保存并关闭告警' : '保存核实结论'
})
const formatReading = value => (typeof value === 'boolean' ? (value ? '是' : '否') : value)

function leave(openFull = false) {
  if (saving.value || (formSnapshot() !== baseline && !window.confirm('核实结论尚未保存，确定放弃修改？'))) return
  dialog.value.close()
  if (openFull && can('menu:alarms')) emit('navigate', 'alarms', { alarmId: props.alarm.alarmId })
}

async function save() {
  if (!canVerify.value || saving.value || !form.result) return
  saving.value = true
  saveError.value = ''
  const body = formSnapshot()
  const close = closeAfterSave.value && canClose.value
  try {
    // 关闭失败后重试时，未改动的核实结论无需再次提交。
    if (savedBody !== body) {
      await api(`/api/v1/alarms/${id}/disposition`, { method: 'POST', body, signal, timeout: 30000 })
      verdict.value = form.result
      savedBody = baseline = body
    }
    if (close && !signal.aborted) {
      await api(`/api/v1/alarms/${id}/actions`, { method: 'POST', body: JSON.stringify({ action: 'CLOSED' }), signal, timeout: 30000 })
    }
    if (signal.aborted) return
    UiMessage.success(close ? '核实结论已保存，告警已关闭' : '核实结论已保存')
    dialog.value.close()
  } catch (error) {
    saveError.value = savedBody === body ? `核实结论已保存，关闭告警失败。${error.message}` : error.message
  } finally {
    if (!signal.aborted && savedBody === body) emit('updated')
    saving.value = false
  }
}

const telemetry = ref(null)
const telemetryBusy = ref(false)
const telemetryError = ref('')
const readings = computed(() =>
  Object.entries(telemetry.value?.properties || {}).filter(([, value]) => value != null && typeof value !== 'object')
)

async function readOptional(path) {
  try {
    return await api(path, { signal })
  } catch (error) {
    if (error.status === 404) return null
    throw error
  }
}

async function loadTelemetry() {
  telemetryBusy.value = true
  try {
    telemetry.value = await readOptional(`/api/v1/devices/${encodeURIComponent(props.alarm.deviceId)}/latest`)
  } catch (error) {
    telemetryError.value = error.message
  } finally {
    telemetryBusy.value = false
  }
}

const aiPath = `/api/v1/ai/alarm-analysis/${id}`
const analysis = ref(null)
const job = ref(null)
const aiBusy = ref(false)
const aiError = ref('')
const causes = computed(() =>
  analysis.value?.causes?.length ? analysis.value.causes.map(item => item.reason) : analysis.value?.possibleReasons || []
)
let pollTimer

async function loadAnalysis(mode = 'read') {
  if (signal.aborted || !canReadAI.value || (mode === 'run' && (aiBusy.value || !canRunAI.value))) return
  aiBusy.value = true
  aiError.value = ''
  try {
    if (mode === 'read') {
      const [saved, current] = await Promise.allSettled([
        readOptional(aiPath),
        can('menu:alarms') ? readOptional(`${aiPath}/progress`) : null
      ])
      analysis.value = saved.value
      job.value = current.value
      aiError.value = current.reason?.message || saved.reason?.message || ''
    } else if (mode === 'run') {
      job.value = await api(`${aiPath}/run`, { method: 'POST', body: '{}', signal, timeout: 30000 })
    } else {
      job.value = await api(`${aiPath}/progress/${encodeURIComponent(job.value.jobId)}`, { signal })
    }
    if (signal.aborted) return
    const next = job.value
    if (next?.status === 'running') {
      pollTimer = window.setTimeout(() => loadAnalysis('poll'), 1200)
      return
    }
    if (next?.status === 'failed') aiError.value = next.error || '研判失败'
    if (next?.status === 'succeeded' && next.analysis && (!analysis.value || next.analysis.createdAt >= analysis.value.createdAt)) {
      analysis.value = next.analysis
    }
    if (analysis.value?.error) aiError.value ||= analysis.value.error
  } catch (error) {
    aiError.value = error.message
  }
  aiBusy.value = false
}

let loaded = false
function showDetails() {
  verifying.value = false
  if (loaded) return
  loaded = true
  if (canReadDevice.value) void loadTelemetry()
  if (canReadAI.value) void loadAnalysis()
}

onMounted(() => {
  dialog.value.showModal()
  if (!verifying.value) showDetails()
})
onBeforeUnmount(() => {
  controller.abort()
  window.clearTimeout(pollTimer)
})
</script>

<template>
  <dialog ref="dialog" aria-labelledby="wb-alarm-title" @cancel.prevent="leave()" @close="emit('close')">
    <header>
      <button class="tab" :aria-pressed="!verifying" :disabled="saving" @click="showDetails">告警详情</button>
      <button v-if="canVerify" class="tab" :aria-pressed="verifying" @click="verifying = true">核实处置</button>
      <button class="wb-icon" aria-label="关闭详情" :disabled="saving" @click="leave()"><X /></button>
    </header>
    <div class="body">
      <div class="meta">
        <strong :class="{ urgent: isCritical(alarm.alarmLevel) }"
          >{{ alarmLevel(alarm.alarmLevel) }} · {{ alarmType(alarm.alarmType) }}</strong
        >
        <span>{{ statusLabel }}</span>
        <time>{{ formatTime(alarm.lastTriggeredAt || alarm.firstTriggeredAt) }}</time>
      </div>
      <h2 id="wb-alarm-title">{{ alarm.deviceName || alarm.deviceId }}</h2>
      <p v-if="locationText" class="location"><MapPin />{{ locationText }}</p>
      <p v-if="headline !== alarmType(alarm.alarmType)">{{ headline }}</p>

      <form v-if="verifying && canVerify" id="wb-verify" @submit.prevent="save">
        <fieldset :disabled="saving">
          <label
            >核实结论
            <select v-model="form.result" required>
              <option value="" disabled>请选择核实结论</option>
              <option v-for="(text, code) in dispositionResults" :key="code" :value="code">{{ text }}</option>
            </select>
          </label>
          <label
            >真实根因
            <select v-model="form.rootCauseCategory">
              <option value="">暂未确定</option>
              <option v-for="(text, code) in rootCauseCategories" :key="code" :value="code">{{ text }}</option>
            </select>
          </label>
          <label class="wide">根因详情<textarea v-model.trim="form.rootCauseDetail" rows="2" maxlength="1000" /></label>
          <label class="wide">处置说明<textarea v-model.trim="form.notes" rows="3" maxlength="2000" /></label>
          <label v-if="canClose" class="wide check"><input v-model="closeAfterSave" type="checkbox" />保存后关闭此告警</label>
        </fieldset>
      </form>
      <template v-else>
        <dl>
          <div>
            <dt>首次发生</dt>
            <dd>{{ formatTime(alarm.firstTriggeredAt) }}</dd>
          </div>
          <div>
            <dt>触发次数</dt>
            <dd>{{ alarm.triggerCount ?? '—' }}</dd>
          </div>
          <div v-if="alarm.componentId">
            <dt>部件</dt>
            <dd>{{ alarm.componentName || alarm.componentId }}</dd>
          </div>
          <div v-if="verdict">
            <dt>核实结论</dt>
            <dd>{{ dispositionResults[verdict] }}</dd>
          </div>
          <div v-if="previous?.arrivedAt">
            <dt>到场时间</dt>
            <dd>{{ formatTime(previous.arrivedAt) }}</dd>
          </div>
        </dl>
        <section v-if="canReadDevice">
          <h3>
            最新遥测 <time v-if="telemetry?.timestamp">{{ formatTime(telemetry.timestamp) }}</time>
          </h3>
          <p v-if="telemetryError" class="error">{{ telemetryError }}</p>
          <dl v-else-if="readings.length" class="readings">
            <div v-for="[key, value] in readings" :key="key">
              <dt>{{ key }}</dt>
              <dd>{{ formatReading(value) }}</dd>
            </div>
          </dl>
          <p v-else class="muted">{{ telemetryBusy ? '正在读取…' : '暂无遥测数据' }}</p>
        </section>
        <section v-if="canReadAI">
          <h3>
            <Sparkles />云端 AI 研判
            <button v-if="canRunAI" class="wb-btn" :disabled="aiBusy" @click="loadAnalysis('run')">
              {{ analysis ? '重新研判' : '开始研判' }}
            </button>
          </h3>
          <p v-if="aiBusy" role="status" class="muted">
            {{ job?.status === 'running' ? job.message || '研判中' : '正在读取任务…' }}
            <span v-if="job?.status === 'running' && Number.isFinite(job.progress)">{{ job.progress }}%</span>
          </p>
          <p v-if="aiError" class="error" role="alert">{{ aiError }}</p>
          <template v-if="analysis && !analysis.error">
            <p class="muted">
              {{ aiBusy || aiError ? '上次研判 · ' : '' }}风险等级 {{ alarmLevel(analysis.riskLevel)
              }}<template v-if="analysis.createdAt"> · {{ formatTime(analysis.createdAt) }}</template>
            </p>
            <p>{{ analysis.summary }}</p>
            <ul v-if="causes.length">
              <li v-for="(reason, index) in causes" :key="index">{{ reason }}</li>
            </ul>
            <p v-if="analysis.suggestions?.length">排查建议 · {{ analysis.suggestions[0] }}</p>
          </template>
          <p v-else-if="!aiBusy && !aiError" class="muted">暂无研判结果</p>
        </section>
      </template>
    </div>
    <footer>
      <p v-if="verifying && saveError" class="error" role="alert">{{ saveError }}</p>
      <button v-if="can('menu:alarms')" class="more" :disabled="saving" @click="leave(true)">完整详情<ArrowUpRight /></button>
      <button class="wb-btn" :disabled="saving" @click="leave()">{{ verifying ? '取消' : '返回' }}</button>
      <button v-if="verifying && canVerify" class="wb-btn primary" form="wb-verify" type="submit" :disabled="saving || !form.result">
        {{ submitLabel }}
      </button>
    </footer>
  </dialog>
</template>

<style scoped>
dialog {
  color-scheme: dark;
  width: min(610px, 94vw);
  max-height: 90dvh;
  margin: auto;
  padding: 0;
  border-radius: 18px;
  border: 1px solid var(--line);
  background: var(--panel);
  color: var(--ink);
  font-size: 14px;
  line-height: 1.6;
  box-shadow: 0 24px 100px #0008;
  overflow: hidden;
}
dialog[open] {
  display: grid;
  grid-template-rows: auto minmax(0, 1fr) auto;
}
dialog::backdrop {
  background: rgb(3 9 17 / 72%);
  backdrop-filter: blur(5px);
}
header,
footer,
.meta,
.location,
.check,
h3,
.more {
  display: flex;
  align-items: center;
  gap: 10px;
}
header,
footer {
  padding: 0 24px;
  flex-wrap: wrap;
}
header {
  border-bottom: 1px solid var(--line);
  gap: 24px;
}
header .wb-icon,
h3 button,
time {
  margin-left: auto;
}
footer {
  border-top: 1px solid var(--line);
  justify-content: flex-end;
  padding-block: 16px;
}
.tab,
.more {
  color: var(--muted);
  background: none;
  border: 0;
  padding: 0;
  cursor: pointer;
}
.tab {
  padding: 16px 0;
  font-size: 15px;
  font-weight: 600;
  border-bottom: 2px solid transparent;
}
.tab[aria-pressed='true'] {
  color: var(--mint);
  border-color: currentColor;
}
.more {
  color: var(--blue);
  margin-right: auto;
  gap: 3px;
}
.tab:hover,
.more:hover {
  color: var(--ink);
}
.body {
  padding: 22px 24px;
  overflow: auto;
  overscroll-behavior: contain;
  overflow-wrap: anywhere;
}
h2,
h3,
p,
dl,
dd,
ul,
fieldset {
  margin: 0;
}
h2 {
  margin: 10px 0 4px;
  font-size: 21px;
  font-weight: 600;
}
h3 {
  font-size: 15px;
  margin-bottom: 8px;
}
h3 :deep(svg) {
  color: var(--mint);
}
p + p,
ul {
  margin-top: 8px;
}
ul {
  padding-left: 18px;
}
.meta,
.location,
time,
dt,
.muted {
  color: var(--muted);
  font-size: 13px;
  font-weight: 400;
}
.location :deep(svg) {
  flex: none;
}
.meta {
  flex-wrap: wrap;
}
.meta strong {
  color: var(--amber);
}
.meta .urgent,
.error {
  color: var(--red);
}
.error {
  margin-top: 12px;
}
footer .error {
  flex-basis: 100%;
  margin: 0;
  overflow-wrap: anywhere;
  max-height: 15dvh;
  overflow: auto;
}
dl,
fieldset {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
  margin-top: 16px;
}
.readings {
  grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
}
section,
fieldset {
  border: none;
  border-top: 1px solid var(--line);
  margin-top: 18px;
  padding: 18px 0 0;
  min-width: 0;
}
.wide {
  grid-column: 1 / -1;
}
select,
textarea {
  display: block;
  width: 100%;
  margin-top: 6px;
  resize: vertical;
  padding: 9px 12px;
  border: 1px solid var(--line);
  border-radius: 8px;
  background: #0c1622;
  color: var(--ink);
  font: inherit;
}
select:focus,
textarea:focus {
  border-color: var(--mint);
}
.check {
  cursor: pointer;
}
.check input {
  accent-color: var(--mint);
  width: 16px;
  height: 16px;
}
@media (max-width: 520px) {
  header,
  footer,
  .body {
    padding-inline: 16px;
  }
  fieldset,
  dl {
    grid-template-columns: 1fr;
  }
  footer {
    gap: 8px;
  }
}
</style>
