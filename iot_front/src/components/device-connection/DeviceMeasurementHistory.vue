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
const selectedField = computed(() => options.value.find(field => field.identifier === property.value) || null)
const unit = computed(() => selectedField.value?.unit || '')
const now = Date.now()
const range = ref([now - 86400000, now])
const page = ref(1),
  total = ref(0),
  rows = ref([]),
  error = ref('')
const hoveredIndex = ref(-1)
const { loading, run, cancel } = useListLoader()
const pageSize = 50

async function load(next = 1) {
  cancel()
  page.value = next
  rows.value = []
  total.value = 0
  error.value = ''
  hoveredIndex.value = -1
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

const CHART = { width: 560, height: 180, left: 54, right: 16, top: 16, bottom: 28 }
const formatAxisVal = v => {
  if (!Number.isFinite(v)) return '—'
  if (Math.abs(v) >= 1000) return String(Math.round(v))
  return Number.isInteger(v) ? String(v) : Number(v.toFixed(2)).toString()
}
const formatShortTime = ts => {
  if (!ts) return ''
  const d = new Date(Number(ts))
  if (Number.isNaN(d.getTime())) return ''
  const pad = n => String(n).padStart(2, '0')
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

const series = computed(() => {
  const numericRows = rows.value
    .map(row => ({ timestamp: Number(row.timestamp), value: Number(row.value) }))
    .filter(row => Number.isFinite(row.timestamp) && Number.isFinite(row.value))
  if (numericRows.length < 2) return null

  const sorted = [...numericRows].sort((a, b) => a.timestamp - b.timestamp)
  const values = sorted.map(row => row.value)
  const dataLow = Math.min(...values)
  const dataHigh = Math.max(...values)

  const field = selectedField.value || {}
  const rawThresholds = [
    { key: 'alarmHigh', label: '高告警', value: field.alarmHigh, tone: 'danger' },
    { key: 'alarmLow', label: '低告警', value: field.alarmLow, tone: 'danger' },
    { key: 'max', label: '上限', value: field.max, tone: 'warning' },
    { key: 'min', label: '下限', value: field.min, tone: 'warning' }
  ].filter(t => t.value != null && Number.isFinite(Number(t.value)))

  const scaleValues = [...values, ...rawThresholds.map(t => Number(t.value))]
  let minY = Math.min(...scaleValues)
  let maxY = Math.max(...scaleValues)
  if (maxY === minY) {
    const pad = Math.abs(maxY) * 0.1 || 1
    minY -= pad
    maxY += pad
  } else {
    const pad = (maxY - minY) * 0.08
    minY -= pad
    maxY += pad
  }

  const plotW = CHART.width - CHART.left - CHART.right
  const plotH = CHART.height - CHART.top - CHART.bottom
  const firstTs = sorted[0].timestamp
  const lastTs = sorted[sorted.length - 1].timestamp
  const tsSpan = lastTs - firstTs

  const xOf = ts => (tsSpan === 0 ? CHART.left + plotW / 2 : CHART.left + (plotW * (ts - firstTs)) / tsSpan)
  const yOf = val => CHART.top + plotH - (plotH * (val - minY)) / (maxY - minY)

  const nodes = sorted.map((row, idx) => ({
    index: idx,
    timestamp: row.timestamp,
    value: row.value,
    x: Number(xOf(row.timestamp).toFixed(2)),
    y: Number(yOf(row.value).toFixed(2))
  }))

  const polyline = nodes.map(n => `${n.x},${n.y}`).join(' ')
  const baselineY = CHART.top + plotH
  const area = `${nodes[0].x},${baselineY} ${polyline} ${nodes[nodes.length - 1].x},${baselineY}`
  const midYVal = (minY + maxY) / 2
  const yTicks = [
    { value: maxY, label: formatAxisVal(maxY), y: CHART.top },
    { value: midYVal, label: formatAxisVal(midYVal), y: CHART.top + plotH / 2 },
    { value: minY, label: formatAxisVal(minY), y: baselineY }
  ]
  const thresholds = rawThresholds.map(t => ({
    ...t,
    value: Number(t.value),
    y: Number(yOf(Number(t.value)).toFixed(2))
  }))

  return {
    dataLow,
    dataHigh,
    firstTs,
    lastTs,
    nodes,
    polyline,
    area,
    yTicks,
    thresholds,
    baselineY,
    showDots: nodes.length <= 60
  }
})

const hoveredNode = computed(() => {
  if (!series.value || hoveredIndex.value < 0) return null
  return series.value.nodes[hoveredIndex.value] || null
})

function onChartMove(event) {
  if (!series.value?.nodes?.length) return
  const svg = event.currentTarget
  const rect = svg.getBoundingClientRect()
  if (!rect.width) return
  const svgX = ((event.clientX - rect.left) / rect.width) * CHART.width
  let best = 0
  let bestDist = Infinity
  for (let i = 0; i < series.value.nodes.length; i++) {
    const dist = Math.abs(series.value.nodes[i].x - svgX)
    if (dist < bestDist) {
      bestDist = dist
      best = i
    }
  }
  hoveredIndex.value = best
}
function onChartLeave() {
  hoveredIndex.value = -1
}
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
      <figure v-if="series" class="measurement-chart">
        <figcaption class="measurement-chart__head">
          <span>本页趋势 · 最低 {{ formatAxisVal(series.dataLow) }}{{ unit }} · 最高 {{ formatAxisVal(series.dataHigh) }}{{ unit }}</span>
          <span v-if="hoveredNode" class="measurement-chart__readout">
            {{ formatTime(hoveredNode.timestamp) }} · <strong>{{ formatAxisVal(hoveredNode.value) }}{{ unit }}</strong>
          </span>
          <span v-else class="measurement-chart__hint">悬停曲线查看单点数值</span>
        </figcaption>
        <svg
          :viewBox="`0 0 ${CHART.width} ${CHART.height}`"
          role="img"
          aria-label="本页测点数值随上报时间的变化"
          @mousemove="onChartMove"
          @mouseleave="onChartLeave"
        >
          <g v-for="tick in series.yTicks" :key="tick.y" class="chart-grid-row">
            <line :x1="CHART.left" :x2="CHART.width - CHART.right" :y1="tick.y" :y2="tick.y" class="chart-grid-line" />
            <text :x="CHART.left - 8" :y="tick.y + 4" text-anchor="end" class="chart-axis-text">
              {{ tick.label }}{{ unit }}
            </text>
          </g>

          <g v-for="th in series.thresholds" :key="th.key" class="chart-threshold" :class="`chart-threshold--${th.tone}`">
            <line :x1="CHART.left" :x2="CHART.width - CHART.right" :y1="th.y" :y2="th.y" class="chart-threshold-line" />
            <text :x="CHART.width - CHART.right - 2" :y="Math.max(CHART.top + 10, th.y - 4)" text-anchor="end" class="chart-threshold-label">
              {{ th.label }} {{ formatAxisVal(th.value) }}{{ unit }}
            </text>
          </g>

          <polygon :points="series.area" class="chart-area" />
          <polyline :points="series.polyline" fill="none" class="chart-line" />

          <g v-if="series.showDots">
            <circle
              v-for="node in series.nodes"
              :key="node.index"
              :cx="node.x"
              :cy="node.y"
              :r="hoveredIndex === node.index ? 4.5 : 2.5"
              class="chart-dot"
              :class="{ 'is-active': hoveredIndex === node.index }"
            />
          </g>

          <g v-if="hoveredNode">
            <line
              :x1="hoveredNode.x"
              :x2="hoveredNode.x"
              :y1="CHART.top"
              :y2="series.baselineY"
              class="chart-crosshair"
            />
            <circle :cx="hoveredNode.x" :cy="hoveredNode.y" r="5" class="chart-dot is-active" />
          </g>

          <text :x="CHART.left" :y="CHART.height - 6" text-anchor="start" class="chart-axis-text">
            {{ formatShortTime(series.firstTs) }}
          </text>
          <text :x="CHART.width - CHART.right" :y="CHART.height - 6" text-anchor="end" class="chart-axis-text">
            {{ formatShortTime(series.lastTs) }}
          </text>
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
.measurement-filters .ui-select {
  width: min(240px, 100%);
}
.measurement-chart {
  margin: 12px 0;
  padding: var(--space-3);
  background: var(--surface-muted);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
}
.measurement-chart__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-bottom: var(--space-2);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
}
.measurement-chart__readout {
  color: var(--primary-text);
  font-variant-numeric: tabular-nums;
}
.measurement-chart__readout strong {
  color: var(--text-strong);
}
.measurement-chart__hint {
  color: var(--text-muted);
}
.measurement-chart svg {
  display: block;
  width: 100%;
  height: auto;
  max-height: 200px;
  cursor: crosshair;
}
.chart-grid-line {
  stroke: var(--chart-grid);
  stroke-width: 1;
}
.chart-axis-text {
  fill: var(--chart-axis);
  font-size: 10px;
  font-family: var(--font-sans);
}
.chart-threshold-line {
  stroke-width: 1;
  stroke-dasharray: 4 3;
}
.chart-threshold--danger .chart-threshold-line {
  stroke: var(--danger);
}
.chart-threshold--danger .chart-threshold-label {
  fill: var(--danger-text);
  font-size: 10px;
}
.chart-threshold--warning .chart-threshold-line {
  stroke: var(--warning);
}
.chart-threshold--warning .chart-threshold-label {
  fill: var(--warning-text);
  font-size: 10px;
}
.chart-area {
  fill: var(--primary);
  fill-opacity: 0.1;
}
.chart-line {
  stroke: var(--primary);
  stroke-width: 2;
  stroke-linejoin: round;
  stroke-linecap: round;
}
.chart-dot {
  fill: var(--surface);
  stroke: var(--primary);
  stroke-width: 1.5;
}
.chart-dot.is-active {
  fill: var(--primary);
  stroke: var(--surface);
  stroke-width: 2;
}
.chart-crosshair {
  stroke: var(--primary-border);
  stroke-width: 1;
  stroke-dasharray: 3 3;
}
</style>
