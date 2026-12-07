<script setup>
import { computed, ref, watch } from 'vue'
import { api, formatTime, isAbort } from '../../api'
import { useListLoader } from '../../composables/useListLoader'
const props = defineProps({ deviceId: String, fields: Array, latest: Array })
const options = computed(() => {
  const known = new Map((props.fields || []).map(f => [f.identifier, f]))
  for (const item of props.latest || []) if (!known.has(item.key)) known.set(item.key, { identifier: item.key })
  return [...known.values()]
})
const property = ref('')
const unit = computed(() => options.value.find(field => field.identifier === property.value)?.unit || '')
const now = Date.now()
const range = ref([now - 86400000, now])
const page = ref(1),
  total = ref(0),
  rows = ref([]),
  error = ref('')
const { loading, run, cancel } = useListLoader()
const pageSize = 50
async function load(next = 1) {
  cancel()
  page.value = next
  rows.value = []
  total.value = 0
  error.value = ''
  if (!property.value || !range.value) return
  const query = new URLSearchParams({
    property: property.value,
    start: String(range.value[0]),
    end: String(range.value[1]),
    page: String(next),
    pageSize: String(pageSize)
  })
  try {
    const data = await run(signal => api(`/api/v1/devices/${encodeURIComponent(props.deviceId)}/properties/history?${query}`, { signal }))
    rows.value = data.items || []
    total.value = data.total
  } catch (e) {
    if (!isAbort(e)) error.value = e.message || '测点历史加载失败'
  }
}
watch([property, range], () => load())
const series = computed(() => {
  const items = rows.value
  if (items.length < 2 || !items.every(row => Number.isFinite(row.value))) return null
  const values = items.map(row => row.value)
  const first = Number(items[0].timestamp),
    last = Number(items.at(-1).timestamp)
  const low = Math.min(...values),
    high = Math.max(...values)
  const points = items
    .map(row =>
      [
        last === first ? 250 : 4 + (492 * (Number(row.timestamp) - first)) / (last - first),
        high === low ? 40 : 76 - (72 * (row.value - low)) / (high - low)
      ].join(',')
    )
    .join(' ')
  return { low, high, points }
})
</script>
<template>
  <section class="connection-section">
    <h3>测点历史</h3>
    <div class="measurement-filters">
      <ui-select v-model="property" filterable allow-create clearable placeholder="选择或输入测点标识" aria-label="测点"
        ><ui-option
          v-for="item in options"
          :key="item.identifier"
          :value="item.identifier"
          :label="item.name && item.name !== item.identifier ? item.name + ' · ' + item.identifier : item.identifier"
      /></ui-select>
      <ui-date-range v-model="range" disable-future aria-label="测点历史时间范围" />
      <ui-button :disabled="!property || loading" @click="load()">刷新</ui-button>
    </div>
    <ui-alert v-if="error" type="error" :title="error" :closable="false" />
    <template v-else-if="property">
      <figure v-if="series">
        <figcaption>本页趋势 · 最低 {{ series.low }}{{ unit }} · 最高 {{ series.high }}{{ unit }}</figcaption>
        <svg viewBox="0 0 500 80" role="img" aria-label="本页测点数值随上报时间的变化">
          <polyline :points="series.points" fill="none" stroke="currentColor" stroke-width="2" />
        </svg>
      </figure>
      <ui-table :loading="loading" :data="rows" empty-text="所选时间内没有该测点的上报"
        ><ui-table-column label="上报时间" min-width="160"
          ><template #default="{ row }">{{ formatTime(row.timestamp) }}</template></ui-table-column
        ><ui-table-column label="测点值" min-width="130"
          ><template #default="{ row }"
            ><span class="field-value"
              >{{ typeof row.value === 'string' ? row.value : JSON.stringify(row.value)
              }}{{ typeof row.value === 'number' ? unit : '' }}</span
            ></template
          ></ui-table-column
        ></ui-table
      >
      <ui-pagination
        v-if="total > pageSize"
        :current-page="page"
        :total="total"
        :page-size="pageSize"
        layout="prev, pager, next"
        @current-change="load"
      />
    </template>
  </section>
</template>
<style scoped src="./connection-section.css"></style>
<style scoped>
.measurement-filters {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 12px;
}
.measurement-filters > * {
  max-width: 100%;
}
.measurement-filters .n-select {
  width: min(240px, 100%);
}
figure {
  margin: 12px 0;
  color: var(--text-secondary);
}
figure svg {
  width: 100%;
  height: 90px;
  color: var(--primary-color, currentColor);
}
</style>
