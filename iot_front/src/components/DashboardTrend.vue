<script setup>
import { computed, ref } from 'vue'
import { compactCount, trendGeometry } from '../dashboard.js'
const props = defineProps({ items: { type: Array, default: () => [] } })
const chart = computed(() => trendGeometry(props.items))
const selected = ref(null)
const total = computed(() => props.items.reduce((sum, item) => sum + item.count, 0))
const selectedPoint = computed(() => props.items.find(item => item.date === selected.value))
const labelIndexes = computed(() => new Set([0, Math.floor((props.items.length - 1) / 2), props.items.length - 1]))
</script>
<template>
  <div class="trend-caption">
    <strong :title="`${total.toLocaleString()} 条新增告警`">{{ compactCount(total) }} <small>条新增告警</small></strong
    ><span aria-live="polite">{{
      selectedPoint ? `${selectedPoint.date} · ${selectedPoint.count.toLocaleString()} 条` : '按首次发生时间统计'
    }}</span>
  </div>
  <div v-if="total" class="trend-plot">
    <svg viewBox="0 0 700 245" role="group" aria-label="每日新增告警趋势">
      <defs>
        <linearGradient id="dashboard-trend-fill" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stop-color="var(--primary)" stop-opacity=".16" />
          <stop offset="100%" stop-color="var(--primary)" stop-opacity=".01" />
        </linearGradient>
      </defs>
      <!-- 趋势面积使用品牌深蓝渐变。 -->
      <g v-for="tick in chart.ticks" :key="tick.value">
        <line :x1="chart.left" x2="672" :y1="tick.y" :y2="tick.y" stroke="var(--chart-grid)" stroke-dasharray="3 5" />
        <text :x="chart.left - 14" :y="tick.y + 4" text-anchor="end">{{ tick.label }}</text>
      </g>
      <polygon :points="chart.area" fill="url(#dashboard-trend-fill)" />
      <polyline :points="chart.line" fill="none" stroke="var(--primary)" stroke-width="2" stroke-linejoin="round" stroke-linecap="round" />
      <!-- 趋势线使用品牌深蓝。 -->
      <g v-for="(point, index) in chart.points" :key="point.date">
        <line
          v-if="selected === point.date"
          :x1="point.x"
          :x2="point.x"
          :y1="20"
          :y2="210"
          stroke="var(--primary-border)"
          stroke-dasharray="3 3"
        />
        <circle
          :cx="point.x"
          :cy="point.y"
          :r="selected === point.date ? 5.5 : 4"
          :fill="selected === point.date ? 'var(--primary)' : 'var(--surface)'"
          stroke="var(--primary)"
          stroke-width="2"
        />
        <!-- 趋势节点与主色一致。 -->
        <circle
          :cx="point.x"
          :cy="point.y"
          r="12"
          fill="transparent"
          tabindex="0"
          role="img"
          :aria-label="`${point.date}：${point.count} 条新增告警`"
          @mouseenter="selected = point.date"
          @mouseleave="selected = null"
          @focus="selected = point.date"
          @blur="selected = null"
        >
          <title>{{ point.date }}：{{ point.count }} 条</title>
        </circle>
        <g
          v-if="selected === point.date"
          class="trend-tooltip"
          :transform="`translate(${Math.min(540, Math.max(chart.left, point.x - 66))}, ${Math.max(6, point.y - 44)})`"
        >
          <rect width="132" height="32" rx="6" />
          <text x="66" y="20" text-anchor="middle">{{ point.date.slice(5) }} · {{ point.count }} 条</text>
        </g>
        <text
          v-if="labelIndexes.has(index)"
          :x="point.x"
          y="233"
          :text-anchor="index === 0 ? 'start' : index === items.length - 1 ? 'end' : 'middle'"
        >
          {{ point.date.slice(5).replace('-', '/') }}
        </text>
      </g>
    </svg>
  </div>
  <ui-empty v-else description="所选时段暂无新增告警" :image-size="76" />
</template>

<style scoped>
.trend-caption {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-3);
  margin-bottom: var(--space-3);
}
.trend-caption > strong {
  white-space: nowrap;
  color: var(--text-strong);
  font-size: 26px;
  font-weight: var(--font-weight-semibold);
  font-variant-numeric: tabular-nums;
}
.trend-caption small {
  color: var(--text-muted);
  font-size: var(--font-size-xs);
  font-weight: 400;
}
.trend-caption > span {
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}
.trend-plot svg {
  display: block;
  width: 100%;
  min-height: 200px;
  overflow: visible;
}
.trend-plot text {
  fill: var(--chart-axis);
  font: var(--font-size-xs) var(--font-sans);
}
.trend-tooltip {
  pointer-events: none;
}
.trend-tooltip rect {
  fill: var(--tooltip-bg);
  stroke: var(--tooltip-border);
  stroke-width: 1;
}
.trend-tooltip text {
  fill: var(--tooltip-text);
  font-weight: 600;
}
.trend-plot circle[tabindex] {
  cursor: pointer;
}
.trend-plot circle[tabindex]:focus {
  outline: none;
  stroke: var(--primary);
  stroke-width: 1.5;
}
@media (max-width: 767px) {
  .trend-caption {
    flex-wrap: wrap;
    gap: 6px;
  }
  .trend-plot svg {
    min-height: 150px;
  }
  .trend-plot text {
    font-size: 22px;
  }
}
</style>
