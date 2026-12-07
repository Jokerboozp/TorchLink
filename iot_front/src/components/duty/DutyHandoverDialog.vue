<script setup>
import { computed, ref } from 'vue'
import { api, notifyError } from '../../api'
import { dateTimeLabel, optionLabels } from '../../fireSafety'
import { UiMessage } from '../../ui/feedback.js'
import { confirmClose } from '../../composables/unsavedGuard'
import RemoteFilterSelect from '../RemoteFilterSelect.vue'
const props = defineProps({ row: { type: Object, required: true }, options: { type: Object, required: true } })
const emit = defineEmits(['close', 'saved'])
const { personName, stationName, shiftName } = optionLabels(props.options)
const takeover = computed(() => !props.row.takeover)
const label = computed(() => (takeover.value ? '接班' : '交班'))
const person = ref(props.row.personnelIds.length === 1 ? props.row.personnelIds[0] : '')
const notes = ref(''),
  previous = ref(''),
  saving = ref(false)
const previousOptions = new Map()
function previousOption(row) {
  previousOptions.set(row.id, row)
  return { value: row.id, label: shiftName(row.shiftId) + ' · ' + dateTimeLabel(row.endAt) }
}
async function submit() {
  if (saving.value || !person.value || (!takeover.value && !notes.value.trim())) return
  saving.value = true
  try {
    await api(`/api/v1/duty/assignments/${encodeURIComponent(props.row.id)}/${takeover.value ? 'takeover' : 'handover'}`, {
      method: 'POST',
      body: JSON.stringify({ personnelId: person.value, notes: notes.value, previousId: previous.value, version: props.row.version })
    })
    UiMessage.success(label.value + '已登记')
    emit('saved')
  } catch (e) {
    notifyError(e)
  } finally {
    saving.value = false
  }
}
async function close() {
  if (!saving.value && (await confirmClose(Boolean(notes.value || previous.value || (props.row.personnelIds.length > 1 && person.value)))))
    emit('close')
}
</script>
<template>
  <ui-dialog
    :model-value="true"
    :title="'登记' + label"
    width="min(580px,94vw)"
    :close-on-click-modal="false"
    :show-close="!saving"
    @update:model-value="v => v || close()"
  >
    <p>{{ stationName(row.stationId) }} · {{ shiftName(row.shiftId) }} · {{ dateTimeLabel(row.startAt) }}</p>
    <ui-form label-position="top" :disabled="saving">
      <ui-form-item :label="label + '人员'" required
        ><ui-select v-model="person"><ui-option v-for="id in row.personnelIds" :key="id" :value="id" :label="personName(id)" /></ui-select
      ></ui-form-item>
      <ui-form-item v-if="takeover" label="承接前班"
        ><RemoteFilterSelect
          v-model="previous"
          :endpoint="'/api/v1/duty/assignments?handoverFor=' + encodeURIComponent(row.id)"
          permission="menu:duty"
          :custom="false"
          :map-item="previousOption"
          placeholder="选择已交班记录（可选）"
      /></ui-form-item>
      <p v-if="previous">{{ previousOptions.get(previous)?.handover?.notes }}</p>
      <ui-form-item :label="takeover ? '接班备注' : '交接事项及待办'" :required="!takeover"
        ><ui-input v-model="notes" type="textarea" :rows="3" maxlength="2000"
      /></ui-form-item>
    </ui-form>
    <template #footer
      ><ui-button :disabled="saving" @click="close">取消</ui-button
      ><ui-button type="primary" :loading="saving" :disabled="!person || (!takeover && !notes.trim())" @click="submit"
        >确认{{ label }}</ui-button
      ></template
    >
  </ui-dialog>
</template>
