<script setup>
import { computed, ref } from 'vue'
import { ChartSpline } from '@lucide/vue'
import { compactCount } from '../../dashboard.js'
import { wallboardTrendModel } from '../../wallboard.js'

const props = defineProps({ items: Array, days: Number, loading: Boolean, failed: Boolean })
const emit = defineEmits(['update:days'])
const chart = computed(() => wallboardTrendModel(props.items))
const hovered = ref(-1)
const current = computed(() => chart.value.points[hovered.value])
const position = p => ({ left: p.x + '%', top: p.y + '%' })
function inspect(event) {
  const box = event.currentTarget.getBoundingClientRect()
  hovered.value = Math.round(((event.clientX - box.left) / box.width) * (chart.value.points.length - 1))
}
</script>

<template>
  <section class="wb-panel trend">
    <div class="wb-heading">
      <h2><ChartSpline />告警趋势</h2>
      <div class="wb-switch" role="group" aria-label="趋势时间范围">
        <button
          v-for="n in [7, 30]"
          :key="n"
          :class="{ active: n === days }"
          :aria-pressed="n === days"
          :disabled="loading"
          @click="emit('update:days', n)"
        >
          {{ n }} 天
        </button>
      </div>
      <slot />
    </div>
    <div v-if="chart.points.length" class="summary">
      <span
        >今日新增 <b>{{ compactCount(chart.points.at(-1).count) }}</b></span
      >
      <span
        >累计 <b>{{ compactCount(chart.total) }}</b></span
      >
      <span
        >日均 <b>{{ chart.avg < 10000 ? chart.avg : compactCount(chart.avg) }}</b></span
      >
    </div>
    <div v-if="chart.points.length" class="plot" @pointermove="inspect" @pointerleave="hovered = -1">
      <div v-for="tick in chart.ticks" :key="tick.y" class="grid-line" :style="{ top: tick.y + '%' }">
        <span>{{ tick.label }}</span>
      </div>
      <svg viewBox="0 0 100 100" preserveAspectRatio="none" role="img" :aria-label="`近 ${days} 天新增告警 ${chart.total} 条`">
        <defs>
          <linearGradient id="trend-glow" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0" stop-color="#56afff" stop-opacity=".34" />
            <stop offset="1" stop-color="#56afff" stop-opacity=".02" />
          </linearGradient>
        </defs>
        <polygon v-if="chart.area" :points="chart.area" fill="url(#trend-glow)" />
        <polyline
          :points="chart.line"
          fill="none"
          stroke="var(--blue)"
          stroke-width="2.5"
          stroke-linejoin="round"
          vector-effect="non-scaling-stroke"
        />
      </svg>
      <template v-for="p in chart.points" :key="p.date">
        <i v-if="days === 7 || hovered === p.index || p === chart.points.at(-1)" :style="position(p)" />
        <span v-if="days === 7 || p.index % 6 === 0 || p === chart.points.at(-1)" class="x" :style="{ left: p.x + '%' }">{{
          p.shortDate
        }}</span>
      </template>
      <div v-if="current" class="tooltip" :style="{ left: `clamp(4em, ${position(current).left}, 100% - 4em)` }">
        {{ current.shortDate }} · {{ current.count }} 条
      </div>
    </div>
    <div v-else class="wb-empty">{{ failed ? '趋势数据不可用' : loading ? '正在读取趋势…' : '暂无趋势数据' }}</div>
  </section>
</template>

<style scoped>
.trend {
  container-type: inline-size;
}
.wb-heading {
  padding-top: 0.9em;
  flex-wrap: wrap;
  row-gap: 0.45em;
}
.wb-switch {
  margin-left: auto;
}
.summary {
  display: flex;
  gap: 1.3em;
  padding: 0.48em 1.5em 0;
  font-size: 0.9em;
  color: var(--muted);
}
.summary b {
  margin-left: 0.25em;
  color: var(--ink);
  font:
    600 1.23em/1.4 'Segoe UI',
    sans-serif;
}
.summary span:first-child b {
  color: var(--blue);
}
.plot {
  position: relative;
  margin: 1.25em 2.95em 3.15em 4.25em;
  flex: 1;
  font-size: 0.86em;
  color: var(--muted);
  cursor: crosshair;
}
.plot svg {
  width: 100%;
  height: 100%;
  position: absolute;
  overflow: visible;
}
.grid-line {
  position: absolute;
  width: 100%;
  border-top: 1px dashed #304156;
}
.grid-line span {
  position: absolute;
  right: calc(100% + 0.8em);
  transform: translateY(-55%);
  white-space: nowrap;
}
.x {
  position: absolute;
  top: calc(100% + 0.6em);
  transform: translateX(-50%);
}
.plot i {
  position: absolute;
  width: 0.65em;
  height: 0.65em;
  border-radius: 50%;
  transform: translate(-50%, -50%);
  border: 2px solid var(--blue);
  background: var(--panel);
}
.tooltip {
  position: absolute;
  transform: translateX(-50%);
  top: -1.4em;
  font-size: 1.05em;
  background: #24364c;
  color: white;
  padding: 0.45em 0.85em;
  border-radius: 7px;
  white-space: nowrap;
  box-shadow: 0 3px 12px #0004;
  pointer-events: none;
}
.wb-main .summary {
  gap: 2em;
  margin-top: 1em;
}
.wb-main .summary b {
  display: block;
  margin: 0;
  font-size: 2em;
}
.wb-main .plot {
  margin-block: 2em 3.5em;
  font-size: 1em;
}
@container (max-width: 405px) {
  .x:nth-of-type(even) {
    display: none;
  }
  .summary {
    gap: 0.75em;
  }
  .plot {
    margin-inline: 3.25em 1.92em;
  }
}
@media (max-height: 810px) and (min-width: 951px) {
  .wb-secondary .summary {
    padding-top: 0;
  }
  .wb-secondary .grid-line:nth-child(even) span {
    display: none;
  }
}
</style>
