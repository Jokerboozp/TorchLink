<script setup>
import { computed, ref } from 'vue'
import { compactCount } from '../../dashboard.js'
import { wallboardTrendModel } from '../../wallboard.js'

const props = defineProps({
  items: { type: Array, default: () => [] },
  days: { type: Number, default: 7 },
  loading: { type: Boolean, default: false }
})

const emit = defineEmits(['update:days'])

const hoveredIdx = ref(-1)
const model = computed(() => wallboardTrendModel(props.items))
const activePoint = computed(() => (hoveredIdx.value >= 0 ? model.value.points[hoveredIdx.value] || null : null))

const xLabelIndices = computed(() => {
  const n = model.value.points.length
  if (n <= 1) return new Set([0])
  if (n <= 7) return new Set(Array.from({ length: n }, (_, i) => i))
  const step = Math.ceil((n - 1) / 4)
  const set = new Set([0, n - 1])
  for (let i = step; i < n - 1; i += step) set.add(i)
  return set
})

const tooltipPos = computed(() => {
  const pt = activePoint.value
  if (!pt) return null
  const boxW = 112
  const boxH = 38
  const x = Math.min(model.value.width - boxW - 6, Math.max(model.value.padLeft, pt.x - boxW / 2))
  const y = Math.max(4, pt.y - boxH - 10)
  return { x, y, w: boxW, h: boxH }
})
</script>

<template>
  <div class="wb-trend">
    <div class="wb-trend__bar">
      <div class="wb-trend__summary">
        <span class="wb-trend__metric">
          <small>周期合计</small>
          <strong>{{ compactCount(model.total) }}</strong>
        </span>
        <span class="wb-trend__metric">
          <small>日均</small>
          <strong>{{ model.avg }}</strong>
        </span>
        <span v-if="model.peak" class="wb-trend__metric is-peak">
          <small>峰值 {{ model.peak.shortDate }}</small>
          <strong>{{ compactCount(model.peak.count) }}</strong>
        </span>
      </div>
      <div class="wb-trend__switch" role="group" aria-label="趋势时间范围">
        <button type="button" :class="{ active: days === 7 }" :disabled="loading" @click="emit('update:days', 7)">7天</button>
        <button type="button" :class="{ active: days === 30 }" :disabled="loading" @click="emit('update:days', 30)">30天</button>
      </div>
    </div>

    <div class="wb-trend__canvas" @mouseleave="hoveredIdx = -1">
      <svg
        v-if="model.points.length"
        :viewBox="`0 0 ${model.width} ${model.height}`"
        class="wb-trend__svg"
        role="img"
        :aria-label="`近 ${days} 天告警趋势，合计 ${model.total} 条`"
      >
        <defs>
          <linearGradient id="wb-trend-area" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stop-color="#38bdf8" stop-opacity="0.34" />
            <stop offset="65%" stop-color="#0ea5e9" stop-opacity="0.08" />
            <stop offset="100%" stop-color="#0ea5e9" stop-opacity="0.0" />
          </linearGradient>
          <linearGradient id="wb-trend-bar" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stop-color="#38bdf8" stop-opacity="0.38" />
            <stop offset="100%" stop-color="#0284c7" stop-opacity="0.06" />
          </linearGradient>
        </defs>

        <!-- Horizontal grid lines & Y ticks -->
        <g v-for="tick in model.ticks" :key="tick.value">
          <line
            :x1="model.padLeft"
            :x2="model.width - model.padRight"
            :y1="tick.y"
            :y2="tick.y"
            stroke="rgba(56, 189, 248, 0.12)"
            stroke-dasharray="3 4"
          />
          <text :x="model.padLeft - 6" :y="tick.y + 3.5" text-anchor="end" class="wb-trend__axis">{{ tick.label }}</text>
        </g>

        <!-- Average reference line -->
        <g v-if="model.total > 0">
          <line
            :x1="model.padLeft"
            :x2="model.width - model.padRight"
            :y1="model.avgY"
            :y2="model.avgY"
            stroke="rgba(251, 191, 36, 0.45)"
            stroke-width="1"
            stroke-dasharray="4 3"
          />
        </g>

        <!-- Subtle vertical bars -->
        <rect
          v-for="pt in model.points"
          :key="`bar-${pt.date}`"
          :x="pt.x - model.barWidth / 2"
          :y="pt.y"
          :width="model.barWidth"
          :height="pt.barHeight"
          rx="2"
          :fill="hoveredIdx === pt.index ? 'rgba(56, 189, 248, 0.62)' : 'url(#wb-trend-bar)'"
        />

        <!-- Area fill & main glow line -->
        <polygon v-if="model.area" :points="model.area" fill="url(#wb-trend-area)" />
        <polyline
          v-if="model.points.length > 1"
          :points="model.line"
          fill="none"
          stroke="#38bdf8"
          stroke-width="2"
          stroke-linejoin="round"
          stroke-linecap="round"
        />

        <!-- Hover crosshair -->
        <line
          v-if="activePoint"
          :x1="activePoint.x"
          :x2="activePoint.x"
          :y1="model.padTop"
          :y2="model.bottomY"
          stroke="rgba(125, 211, 252, 0.55)"
          stroke-dasharray="2 3"
        />

        <!-- Data nodes + X labels + wide hover targets -->
        <g v-for="pt in model.points" :key="pt.date">
          <circle
            v-if="model.points.length <= 14 || hoveredIdx === pt.index || (model.peak && model.peak.date === pt.date)"
            :cx="pt.x"
            :cy="pt.y"
            :r="hoveredIdx === pt.index ? 4.5 : model.peak && model.peak.date === pt.date ? 3.5 : 2.5"
            :fill="hoveredIdx === pt.index ? '#f8fafc' : model.peak && model.peak.date === pt.date ? '#fbbf24' : '#0b1830'"
            :stroke="model.peak && model.peak.date === pt.date && hoveredIdx !== pt.index ? '#fbbf24' : '#38bdf8'"
            stroke-width="1.8"
          />
          <text
            v-if="xLabelIndices.has(pt.index)"
            :x="pt.x"
            :y="model.height - 6"
            :text-anchor="pt.index === 0 ? 'start' : pt.index === model.points.length - 1 ? 'end' : 'middle'"
            class="wb-trend__axis"
          >
            {{ pt.shortDate }}
          </text>
          <rect
            :x="pt.x - Math.max(8, model.plotW / Math.max(1, model.points.length) / 2)"
            :y="model.padTop"
            :width="Math.max(16, model.plotW / Math.max(1, model.points.length))"
            :height="model.plotH + 14"
            fill="transparent"
            class="wb-trend__hit"
            @mouseenter="hoveredIdx = pt.index"
          />
        </g>

        <!-- Floating SVG tooltip -->
        <g v-if="activePoint && tooltipPos" class="wb-trend__tip" :transform="`translate(${tooltipPos.x}, ${tooltipPos.y})`">
          <rect :width="tooltipPos.w" :height="tooltipPos.h" rx="5" fill="rgba(4, 12, 28, 0.94)" stroke="rgba(56, 189, 248, 0.55)" />
          <text :x="tooltipPos.w / 2" y="15" text-anchor="middle" class="wb-trend__tip-date">{{ activePoint.date }}</text>
          <text :x="tooltipPos.w / 2" y="30" text-anchor="middle" class="wb-trend__tip-val">
            新增告警 {{ activePoint.count }} 条
          </text>
        </g>
      </svg>

      <div v-else class="wb-trend__empty">暂无告警趋势数据</div>
    </div>
  </div>
</template>

<style scoped>
.wb-trend {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-height: 0;
}
.wb-trend__bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.wb-trend__summary {
  display: flex;
  align-items: baseline;
  gap: 12px;
  flex-wrap: wrap;
}
.wb-trend__metric {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
}
.wb-trend__metric small {
  font-size: 11px;
  color: #7e98ba;
}
.wb-trend__metric strong {
  font-size: 14px;
  font-weight: 700;
  color: #e0f2fe;
  font-variant-numeric: tabular-nums;
}
.wb-trend__metric.is-peak strong {
  color: #fbbf24;
}
.wb-trend__switch {
  display: inline-flex;
  border: 1px solid rgba(56, 189, 248, 0.25);
  border-radius: 5px;
  overflow: hidden;
  background: rgba(5, 14, 30, 0.65);
  flex-shrink: 0;
}
.wb-trend__switch button {
  padding: 2px 8px;
  border: 0;
  background: transparent;
  color: #8ba5c6;
  font-size: 11px;
  cursor: pointer;
  transition: background-color 0.15s ease, color 0.15s ease;
}
.wb-trend__switch button.active {
  background: rgba(56, 189, 248, 0.22);
  color: #7dd3fc;
  font-weight: 600;
}
.wb-trend__switch button:hover:not(.active) {
  color: #e2e8f0;
}
.wb-trend__canvas {
  position: relative;
  width: 100%;
  background: rgba(3, 10, 23, 0.45);
  border: 1px solid rgba(56, 189, 248, 0.1);
  border-radius: 6px;
  padding: 2px 2px 0;
}
.wb-trend__svg {
  display: block;
  width: 100%;
  height: 142px;
  overflow: visible;
}
.wb-trend__axis {
  fill: #6e88ab;
  font-size: 10px;
  font-variant-numeric: tabular-nums;
}
.wb-trend__hit {
  cursor: crosshair;
}
.wb-trend__tip {
  pointer-events: none;
}
.wb-trend__tip-date {
  fill: #94a3b8;
  font-size: 10px;
  font-variant-numeric: tabular-nums;
}
.wb-trend__tip-val {
  fill: #38bdf8;
  font-size: 11px;
  font-weight: 600;
}
.wb-trend__empty {
  height: 142px;
  display: grid;
  place-items: center;
  color: #6e88ab;
  font-size: 12px;
}
</style>
