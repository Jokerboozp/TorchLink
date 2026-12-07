<script setup>
// 告警核实：记录现场核实结论（真实火警、误报、测试、检修、设备故障）、到场时间与处置说明。
// 火灾类和紧急告警关闭前必须核实；关闭后结论不再修改。
import { reactive, ref, watch } from 'vue'
import { api, formatTime, isAbort } from '../api'
import { errorMessage } from '../presentation'
import { UiMessage } from '../ui/feedback.js'
import { dispositionResults, requiresVerification } from '../labels'
import { useUnsavedGuard } from '../composables/unsavedGuard.js'
import RemoteFilterSelect from './RemoteFilterSelect.vue'
import { can } from '../permissions'
import { useListLoader } from '../composables/useListLoader'

const props = defineProps({ alarm: { type: Object, required: true } })
const emit = defineEmits(['updated'])
const form = reactive({ result: '', notes: '', arrivedAt: '', dispatchId: '' })
const saving = ref(false),
  error = ref(''),
  editing = ref(false)
const toInput = ms => {
  if (!ms) return ''
  const d = new Date(ms)
  d.setMinutes(d.getMinutes() - d.getTimezoneOffset())
  return d.toISOString().slice(0, 16)
}
const formFor = alarm => {
  const d = alarm?.disposition
  return { result: d?.result || '', notes: d?.notes || '', arrivedAt: toInput(d?.arrivedAt), dispatchId: d?.dispatchId || '' }
}
const dispatch = ref(null)
const dispatchError = ref('')
const dispatchLoading = ref(false)
const dispatchLoader = useListLoader(dispatchLoading)
const dispatchOption = row => ({ value: row.id, label: [row.title, row.location, formatTime(row.startedAt)].filter(Boolean).join(' · ') })
watch(
  () => can('menu:fireStations') && form.dispatchId,
  async id => {
    dispatchLoader.cancel()
    dispatch.value = null
    dispatchError.value = ''
    if (!id) return
    try {
      dispatch.value = await dispatchLoader.run(signal => api(`/api/v1/fire-dispatches/${encodeURIComponent(id)}`, { signal }))
    } catch (e) {
      if (!isAbort(e)) dispatchError.value = errorMessage(e)
    }
  }
)
let baseline = ''
let savedDispatchId = ''
// 正在编辑且内容与已保存结论不同：视为未保存。
const dirty = () => editing.value && JSON.stringify(form) !== baseline
function reset(alarm) {
  Object.assign(form, formFor(alarm))
  savedDispatchId = form.dispatchId
  baseline = JSON.stringify(form)
  editing.value = !alarm?.disposition && alarm?.status !== 'CLOSED'
  error.value = ''
}
// 详情会因附件上传、媒体轮询等原因整体替换；只有换了告警，或已保存的结论/状态变化且用户没有未保存输入时才重置表单。
watch(
  () => [props.alarm?.alarmId, JSON.stringify(props.alarm?.disposition || null), props.alarm?.status],
  ([id], previous) => {
    if (previous && id === previous[0] && dirty()) return
    reset(props.alarm)
  },
  { immediate: true }
)
useUnsavedGuard(dirty)
defineExpose({ dirty })
function cancelEdit() {
  reset(props.alarm)
  editing.value = false
}

async function save() {
  if (saving.value) return
  if (!form.result) {
    error.value = '请选择核实结论'
    return
  }
  saving.value = true
  error.value = ''
  try {
    const body = { result: form.result, notes: form.notes, arrivedAt: form.arrivedAt ? new Date(form.arrivedAt).getTime() : 0 }
    if (can('menu:fireStations') && form.dispatchId !== savedDispatchId) body.dispatchId = form.dispatchId
    const updated = await api(`/api/v1/alarms/${encodeURIComponent(props.alarm.alarmId)}/disposition`, {
      method: 'POST',
      body: JSON.stringify(body)
    })
    editing.value = false
    baseline = JSON.stringify(form)
    UiMessage.success('核实结论已保存')
    emit('updated', updated)
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <ui-card shadow="never" class="top-gap">
    <template #header>
      <div class="card-header">
        <strong>核实处置</strong>
        <ui-button
          v-if="alarm.disposition && !editing && alarm.status !== 'CLOSED'"
          v-permission="'POST /api/v1/alarms/:id/disposition'"
          text
          size="small"
          @click="editing = true"
          >修改</ui-button
        >
      </div>
    </template>
    <ui-alert
      v-if="!alarm.disposition && requiresVerification(alarm) && alarm.status !== 'CLOSED'"
      type="warning"
      :closable="false"
      title="火灾类或紧急告警须先填写核实结论才能关闭"
      class="disposition-gap"
    />
    <ui-descriptions v-if="alarm.disposition && !editing" :column="1" border>
      <ui-descriptions-item label="核实结论">{{
        dispositionResults[alarm.disposition.result] || alarm.disposition.result
      }}</ui-descriptions-item>
      <ui-descriptions-item label="核实人 / 时间"
        >{{ alarm.disposition.handler }} · {{ formatTime(alarm.disposition.verifiedAt) }}</ui-descriptions-item
      >
      <ui-descriptions-item v-if="alarm.disposition.arrivedAt" label="到场时间">{{
        formatTime(alarm.disposition.arrivedAt)
      }}</ui-descriptions-item>
      <ui-descriptions-item v-if="alarm.disposition.notes" label="处置说明">{{ alarm.disposition.notes }}</ui-descriptions-item>
    </ui-descriptions>
    <ui-empty v-else-if="!editing" description="未填写核实结论" :image-size="48" />
    <ui-form v-else label-position="top" :disabled="saving">
      <ui-alert v-if="error" type="error" :title="error" :closable="false" class="disposition-gap" />
      <ui-form-item label="核实结论" required>
        <ui-radio-group v-model="form.result"
          ><ui-radio-button v-for="(text, value) in dispositionResults" :key="value" :value="value">{{
            text
          }}</ui-radio-button></ui-radio-group
        >
      </ui-form-item>
      <ui-form-item label="到场时间（可选）"
        ><input v-model="form.arrivedAt" type="datetime-local" class="disposition-time"
      /></ui-form-item>
      <ui-form-item v-if="can('menu:fireStations')" label="关联出勤记录">
        <RemoteFilterSelect
          v-model="form.dispatchId"
          permission="menu:fireStations"
          endpoint="/api/v1/fire-dispatches"
          :map-item="dispatchOption"
          :custom="false"
          placeholder="按出勤标题、地点、人员或记录编号搜索"
          aria-label="关联出勤记录"
        />
      </ui-form-item>
      <ui-form-item label="处置说明"
        ><ui-input v-model="form.notes" type="textarea" :rows="3" maxlength="2000" placeholder="现场情况、处置措施、误报原因等"
      /></ui-form-item>
      <ui-button v-permission="'POST /api/v1/alarms/:id/disposition'" type="primary" :loading="saving" @click="save"
        >保存核实结论</ui-button
      >
      <ui-button v-if="alarm.disposition" :disabled="saving" @click="cancelEdit">取消</ui-button>
    </ui-form>
    <div v-if="can('menu:fireStations') && form.dispatchId" class="top-gap">
      <small v-if="dispatchLoading">正在读取出勤记录…</small>
      <ui-alert v-else-if="dispatchError" type="error" :title="dispatchError" :closable="false" />
      <ui-descriptions v-else-if="dispatch" :column="1" border>
        <ui-descriptions-item label="关联出勤">{{ dispatch.title }} · {{ dispatch.location }}</ui-descriptions-item>
        <ui-descriptions-item label="出勤时间">{{ formatTime(dispatch.startedAt) }}</ui-descriptions-item>
        <ui-descriptions-item label="归队情况">{{
          dispatch.returnedAt ? formatTime(dispatch.returnedAt) : '尚未归队'
        }}</ui-descriptions-item>
        <ui-descriptions-item v-if="dispatch.summary" label="归队总结">{{ dispatch.summary }}</ui-descriptions-item>
      </ui-descriptions>
    </div>
  </ui-card>
</template>

<style scoped>
.disposition-gap {
  margin-bottom: var(--space-3);
}
.disposition-time {
  height: 32px;
  padding: 0 var(--space-2);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface);
  color: var(--text-strong);
}
</style>
