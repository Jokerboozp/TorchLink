<script setup>
// 告警核实：记录现场核实结论、结构化真实根因（供云端 AI 归因沉淀复用）、到场时间与处置说明。
import { reactive, ref, watch } from 'vue'
import { api, formatTime } from '../api'
import { errorMessage } from '../presentation'
import { UiMessage } from '../ui/feedback.js'
import { dispositionResults, requiresVerification, rootCauseCategories } from '../labels'
import { useUnsavedGuard } from '../composables/unsavedGuard.js'

const props = defineProps({ alarm: { type: Object, required: true } })
const emit = defineEmits(['updated'])

const form = reactive({ result: '', rootCauseCategory: '', rootCauseDetail: '', notes: '', arrivedAt: null })
const saving = ref(false),
  error = ref(''),
  editing = ref(false)
const formFor = alarm => {
  const d = alarm?.disposition
  return {
    result: d?.result || '',
    rootCauseCategory: d?.rootCauseCategory || '',
    rootCauseDetail: d?.rootCauseDetail || '',
    notes: d?.notes || '',
    arrivedAt: d?.arrivedAt ? Number(d.arrivedAt) : null
  }
}
let baseline = ''
const dirty = () => editing.value && JSON.stringify(form) !== baseline
const hasResult = () => Boolean(form.result)
function reset(alarm) {
  Object.assign(form, formFor(alarm))
  baseline = JSON.stringify(form)
  editing.value = !alarm?.disposition && alarm?.status !== 'CLOSED'
  error.value = ''
}
watch(
  () => [props.alarm?.alarmId, JSON.stringify(props.alarm?.disposition || null), props.alarm?.status],
  ([id], previous) => {
    if (previous && id === previous[0] && dirty()) return
    reset(props.alarm)
  },
  { immediate: true }
)
useUnsavedGuard(dirty)
defineExpose({ dirty, hasResult, save })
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
  let arrivedAt = form.arrivedAt ? Number(form.arrivedAt) : 0
  if (arrivedAt) {
    const triggeredAt = Number(props.alarm?.firstTriggeredAt || 0)
    const alarmMinuteStart = triggeredAt > 0 ? Math.floor(triggeredAt / 60000) * 60000 : 0
    if (alarmMinuteStart > 0 && arrivedAt < alarmMinuteStart) {
      error.value = `到场时间不能早于告警首次发生时间（${formatTime(triggeredAt)}）`
      return
    }
    if (arrivedAt > Date.now()) {
      error.value = '到场时间不能晚于当前时间'
      return
    }
    if (triggeredAt > 0 && arrivedAt < triggeredAt) {
      arrivedAt = triggeredAt
    }
  }
  saving.value = true
  error.value = ''
  try {
    const body = {
      result: form.result,
      rootCauseCategory: form.rootCauseCategory,
      rootCauseDetail: form.rootCauseDetail,
      notes: form.notes,
      arrivedAt
    }
    const updated = await api(`/api/v1/alarms/${encodeURIComponent(props.alarm.alarmId)}/disposition`, {
      method: 'POST',
      body: JSON.stringify(body)
    })
    editing.value = false
    baseline = JSON.stringify(form)
    UiMessage.success('核实结论与真实根因已保存')
    emit('updated', updated)
    return updated
  } catch (e) {
    error.value = errorMessage(e)
    return null
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <ui-card shadow="never" class="top-gap">
    <template #header>
      <div class="card-header">
        <strong>核实处置与根因沉淀</strong>
        <ui-button
          v-if="alarm.disposition && !editing && alarm.status !== 'CLOSED'"
          v-permission="'POST /api/v1/alarms/:id/disposition'"
          plain
          type="primary"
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
      <ui-descriptions-item v-if="alarm.disposition.rootCauseCategory" label="真实根因分类">{{
        rootCauseCategories[alarm.disposition.rootCauseCategory] || alarm.disposition.rootCauseCategory
      }}</ui-descriptions-item>
      <ui-descriptions-item v-if="alarm.disposition.rootCauseDetail" label="真实根因详情">{{
        alarm.disposition.rootCauseDetail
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
      <ui-form-item label="真实根因分类（沉淀供后续 AI 告警归因复用）">
        <ui-select v-model="form.rootCauseCategory" clearable placeholder="请选择现场核实的真实根因分类">
          <ui-option v-for="(label, code) in rootCauseCategories" :key="code" :value="code" :label="label" />
        </ui-select>
      </ui-form-item>
      <ui-form-item label="真实根因详情（可选）">
        <ui-input v-model="form.rootCauseDetail" maxlength="500" placeholder="例如：3楼走廊吊顶施工切割粉尘触发光电烟感" />
      </ui-form-item>
      <ui-form-item label="到场时间（可选）"
        ><ui-date-time v-model="form.arrivedAt" clearable disable-future placeholder="选择到场时间"
      /></ui-form-item>
      <ui-form-item label="处置说明"
        ><ui-input v-model="form.notes" type="textarea" :rows="3" maxlength="2000" placeholder="现场情况、处置措施、误报原因等"
      /></ui-form-item>
      <div class="disposition-actions">
        <ui-button v-permission="'POST /api/v1/alarms/:id/disposition'" type="primary" :loading="saving" @click="save"
          >保存核实结论</ui-button
        >
        <ui-button v-if="alarm.disposition" :disabled="saving" @click="cancelEdit">取消</ui-button>
      </div>
    </ui-form>
  </ui-card>
</template>

<style scoped>
.disposition-gap {
  margin-bottom: var(--space-3);
}
.disposition-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-3);
  padding-top: var(--space-1);
}
</style>
