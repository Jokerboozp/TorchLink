<script setup>
import { onMounted, ref } from 'vue'
import { api, formatTime, isAbort } from '../api'
import { useListLoader } from '../composables/useListLoader'
import { UiMessage } from '../ui/feedback.js'

const items = ref([])
const loading = ref(false)
const retrying = ref(null)
const next = ref(0)
const error = ref('')
const loader = useListLoader(loading)

async function load(more = false) {
  error.value = ''
  try {
    const query = more ? `?before=${next.value}` : ''
    const data = await loader.run(signal => api(`/api/v1/alarms/notifications/failed${query}`, { signal }))
    items.value = more ? [...items.value, ...data.items] : data.items
    next.value = data.nextBefore || 0
  } catch (e) {
    if (!isAbort(e)) error.value = e.message || '读取失败通知时出错'
  }
}

async function retry(row) {
  if (retrying.value !== null) return
  retrying.value = row.id
  try {
    await api(`/api/v1/alarms/${encodeURIComponent(row.alarmId)}/notifications/${row.id}/retry`, {
      method: 'POST',
      body: JSON.stringify({ retryCount: row.retryCount })
    })
    UiMessage.success('已加入补发队列')
    await load()
  } catch (e) {
    error.value = e.message || '补发请求失败'
  } finally {
    retrying.value = null
  }
}
onMounted(() => load())
</script>

<template>
  <ui-button size="small" :loading="loading" @click="load()">刷新</ui-button>
  <ui-alert v-if="error" type="error" :title="error" :closable="false" />
  <ui-table :data="items" :loading="loading" empty-text="没有失败通知">
    <ui-table-column label="设备 / 告警" min-width="150"
      ><template #default="{ row }">{{ row.deviceName || '设备告警' }} · {{ row.alarmId }}</template></ui-table-column
    >
    <ui-table-column label="通知" min-width="140"
      ><template #default="{ row }"
        >{{ row.policyName || row.policyId }} · {{ row.kind === 'recovery' ? '恢复通知' : `第 ${row.stage + 1} 级` }} ·
        {{ row.channelId }}</template
      ></ui-table-column
    >
    <ui-table-column prop="lastError" label="失败原因" min-width="150" />
    <ui-table-column label="最近补发" min-width="135"
      ><template #default="{ row }">{{
        row.retriedBy ? row.retriedBy + ' · ' + formatTime(row.retriedAt) : '—'
      }}</template></ui-table-column
    >
    <ui-table-column label="处理" width="115"
      ><template #default="{ row }">
        <span v-if="!row.retryable">告警已处理</span>
        <ui-button
          v-else
          v-permission="'POST /api/v1/alarms/:id/notifications/:taskId/retry'"
          size="small"
          :loading="retrying === row.id"
          :disabled="loading || retrying !== null"
          @click="retry(row)"
          >补发</ui-button
        >
      </template></ui-table-column
    >
  </ui-table>
  <ui-button v-if="next" size="small" :loading="loading" @click="load(true)">加载更多</ui-button>
</template>
