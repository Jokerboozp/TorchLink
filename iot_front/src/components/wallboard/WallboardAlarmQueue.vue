<script setup>
import { computed, ref, watch } from 'vue'
import {
  ArrowUpRight,
  BellRing,
  Check,
  Clock3,
  Droplets,
  Flame,
  MapPin,
  PowerOff,
  ShieldCheck,
  Siren,
  Thermometer,
  TriangleAlert,
  WifiOff,
  Zap
} from '@lucide/vue'
import { formatTime } from '../../api'
import { alarmLevel, alarmType } from '../../labels'
import { can } from '../../permissions'
import { alarmElapsedMs, alarmHeadline, alarmLocationText, formatElapsedMs, isSlaBreached } from '../../wallboard.js'

const props = defineProps({
  alarms: { type: Array, required: true },
  counts: { type: Object, required: true },
  status: { type: String, required: true },
  focusId: String,
  nowMs: Number,
  ackingId: String,
  lastSync: String,
  failed: Boolean,
  canAck: Boolean
})
const emit = defineEmits(['switch', 'select', 'ack', 'detail', 'open-alarms'])
const list = ref(null)
const pending = computed(() => props.status === 'ACTIVE')
const canVerify = computed(() => can('POST /api/v1/alarms/:id/disposition'))
const tabs = { ACTIVE: '待接警', ACKED: '已接警' }
const icons = {
  FIRE: Flame,
  FIRE_RISK: Flame,
  FLAME_DETECTED: Flame,
  SMOKE_DETECTED: Flame,
  WATER_PRESSURE_LOW: Droplets,
  WATER_LEVEL_ABNORMAL: Droplets,
  MANUAL_ALARM: Siren,
  DEVICE_OFFLINE: WifiOff,
  DEVICE_FAULT: PowerOff,
  HIGH_TEMPERATURE: Thermometer,
  ELECTRICAL_FIRE: Zap
}
const rows = computed(() =>
  props.alarms.map(alarm => {
    const type = alarmType(alarm.alarmType)
    const content = alarmHeadline(alarm)
    const time = alarm.firstTriggeredAt || alarm.lastTriggeredAt
    const elapsedMs = pending.value ? alarmElapsedMs(alarm, props.nowMs) : 0
    return {
      alarm,
      type,
      time,
      content: content === type ? '' : content,
      level: alarmLevel(alarm.alarmLevel),
      device: alarm.deviceName || alarm.deviceId,
      location: alarmLocationText(alarm),
      at: formatTime(time),
      icon: icons[alarm.alarmType] || TriangleAlert,
      overdue: pending.value && isSlaBreached(alarm, props.nowMs),
      elapsedText: time ? formatElapsedMs(elapsedMs) : '—'
    }
  })
)
const emptyMessage = computed(() => {
  if (props.failed) return '暂时无法确认告警状态'
  if (props.counts[props.status] == null) return '正在同步告警…'
  return pending.value ? '暂无待接警记录' : '暂无已接警记录'
})

// 只移动队列内的滚动条，避免窄屏下定位警情时把整张平面图推离视口。
watch(
  [() => props.focusId, () => props.status],
  () => {
    const box = list.value
    const current = box?.querySelector('.selected')
    if (!current) return
    const item = current.getBoundingClientRect()
    const bounds = box.getBoundingClientRect()
    if (item.top < bounds.top) box.scrollTop += item.top - bounds.top - 6
    else if (item.bottom > bounds.bottom) box.scrollTop += item.bottom - bounds.bottom + 6
  },
  { flush: 'post' }
)
</script>

<template>
  <section class="wb-panel alarm-queue" aria-label="实时告警">
    <header class="wb-heading">
      <h2><BellRing />实时告警</h2>
      <button v-if="can('menu:alarms')" class="more" @click="emit('open-alarms')">告警中心<ArrowUpRight /></button>
    </header>
    <div class="tabs" role="group" aria-label="接警状态">
      <button
        v-for="(label, key) in tabs"
        :key="key"
        :class="{ active: key === status }"
        :aria-pressed="key === status"
        @click="emit('switch', key)"
      >
        {{ label }}<b :class="{ urgent: key === 'ACTIVE' && counts[key] }">{{ counts[key] ?? '—' }}</b>
      </button>
    </div>
    <div v-if="rows.length" ref="list" class="queue-list">
      <article
        v-for="row in rows"
        :key="row.alarm.alarmId"
        :class="{ selected: row.alarm.alarmId === focusId }"
        :data-level="row.alarm.alarmLevel?.toUpperCase()"
      >
        <button class="select-alarm" :aria-expanded="row.alarm.alarmId === focusId" @click="emit('select', row.alarm)">
          <span class="row-title">
            <component :is="row.icon" /><strong>{{ row.type }}</strong
            ><span class="level">{{ row.level }}</span>
            <time :title="row.at">{{ row.at.split(' ').at(-1) }}</time>
          </span>
          <span class="device">{{ row.device }}</span>
          <span v-if="row.content && row.alarm.alarmId === focusId" class="content">{{ row.content }}</span>
          <span class="location"
            ><MapPin /><span :title="row.location">{{ row.location || '未标注位置' }}</span></span
          >
        </button>
        <div class="row-end">
          <span
            v-if="pending"
            class="elapsed"
            :class="{ overdue: row.overdue }"
            title="从首次触发开始计时，满 3 分钟标记超时"
          >
            <Clock3 />{{ row.overdue ? '超时' : '等待' }} {{ row.elapsedText }}
          </span>
          <span v-else class="elapsed"><Check />已接警</span>
          <template v-if="row.alarm.alarmId === focusId">
            <button class="detail" @click="emit('detail', row.alarm)">详情</button>
            <button v-if="canVerify" class="wb-btn" @click="emit('detail', row.alarm, true)">核实</button>
            <button v-if="canAck && pending" class="wb-btn primary" :disabled="!!ackingId" @click="emit('ack', row.alarm)">
              <Check />{{ ackingId === row.alarm.alarmId ? '接警中' : '确认接警' }}
            </button>
          </template>
        </div>
      </article>
    </div>
    <div v-else class="wb-empty" role="status">
      <TriangleAlert v-if="failed" class="failure" />
      <ShieldCheck v-else-if="counts[status] === 0" />
      <strong>{{ emptyMessage }}</strong>
      <button v-if="!failed && pending && counts.ACKED" class="wb-btn" @click="emit('switch', 'ACKED')">查看已接警记录</button>
    </div>
    <footer>
      <span v-if="counts[status] > rows.length">最近 {{ rows.length }} 条 · 共 {{ counts[status] }} 条</span>
      <span v-else>{{ pending ? '接警时限 3 分钟' : '已确认，尚未结束' }}</span>
      <span v-if="lastSync">同步于 {{ lastSync }}</span>
    </footer>
  </section>
</template>

<style scoped>
.alarm-queue {
  grid-area: queue;
}
.more,
.tabs,
.tabs button,
.row-title,
.location,
.elapsed,
.row-end,
footer {
  display: flex;
  align-items: center;
}
.more {
  font-size: 0.92em;
  gap: 0.28em;
}
.more:hover,
.detail:hover {
  color: var(--mint);
}
.tabs {
  margin: 0.85em 1.35em 0;
  gap: 1.75em;
  border-bottom: 1px solid var(--line);
}
.tabs button {
  position: relative;
  color: var(--muted);
  gap: 0.5em;
  padding: 0.65em 0 0.9em;
}
.tabs .active {
  color: var(--ink);
  font-weight: 600;
}
.tabs .active::after {
  content: '';
  height: 3px;
  position: absolute;
  inset: auto 0 -1px;
  border-radius: 3px;
  background: var(--mint);
}
.tabs b {
  border-radius: 6px;
  font:
    600 0.94em/1.55 'Segoe UI',
    sans-serif;
  padding: 0 0.55em;
  background: #293a50;
  color: #c4d3e5;
}
.tabs b.urgent {
  background: #492930;
  color: #ff9292;
}
.queue-list {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 0.95em 0.95em 0.4em;
  overscroll-behavior: contain;
}
article {
  --tone: var(--blue);
  position: relative;
  margin-bottom: 0.3em;
  border: 1px solid transparent;
  border-bottom-color: var(--line);
  padding: 1em 0.8em;
}
article:last-child {
  border-bottom-color: transparent;
}
article[data-level='CRITICAL'] {
  --tone: var(--red);
}
article[data-level='HIGH'] {
  --tone: var(--amber);
}
article[data-level='MEDIUM'] {
  --tone: #f1cf73;
}
article:not(.selected):hover {
  background: #19283b;
  border-radius: 10px;
}
article.selected {
  background: linear-gradient(110deg, color-mix(in srgb, var(--tone) 11%, var(--panel)), color-mix(in srgb, var(--tone) 3%, var(--panel)));
  border: 1px solid color-mix(in srgb, var(--tone) 53%, var(--panel));
  border-radius: 11px;
  padding: 1em;
}
.select-alarm {
  width: 100%;
  display: grid;
  gap: 0.4em;
  text-align: left;
  grid-template-columns: minmax(0, 1fr);
  overflow-wrap: anywhere;
}
.row-title {
  gap: 0.55em;
  line-height: 1.3;
  color: var(--tone);
}
.row-title strong {
  color: var(--ink);
  font-size: 1.12em;
  font-weight: 600;
}
.row-title .lucide {
  height: 1.33em;
  width: 1.33em;
}
.level {
  font-size: 0.82em;
  font-weight: 600;
  line-height: 1.65;
  border-radius: 5px;
  padding: 0 0.5em;
  background: color-mix(in srgb, var(--tone) 14%, transparent);
}
time {
  font:
    500 0.94em 'Segoe UI',
    sans-serif;
  font-variant-numeric: tabular-nums;
  color: var(--muted);
  margin-left: auto;
}
.device {
  font-weight: 500;
  color: #d5dfed;
}
.content,
.location {
  font-size: 0.92em;
  color: var(--muted);
  gap: 0.33em;
}
.selected .content {
  color: #c6d3e0;
  max-height: 4.5em;
  overflow: auto;
}
article:not(.selected) .location span,
article:not(.selected) .device {
  text-overflow: ellipsis;
  white-space: nowrap;
  overflow: hidden;
}
.location .lucide {
  width: 1.05em;
  height: 1.05em;
}
.row-end {
  margin-top: 0.55em;
  gap: 0.6em;
  flex-wrap: wrap;
  font-size: 0.93em;
}
.selected .row-end {
  margin-top: 1em;
}
.elapsed {
  margin-right: auto;
  color: var(--muted);
  font-size: 0.94em;
  gap: 0.4em;
}
.elapsed.overdue {
  color: var(--amber);
}
.detail {
  padding: 0.4em 0.15em;
  color: #c7d4e4;
}
.wb-empty .lucide {
  width: 3.6em;
  height: 3.6em;
  color: var(--mint);
  stroke-width: 1.25;
}
.wb-empty .failure {
  color: var(--amber);
}
.wb-empty strong {
  color: #c6d6e7;
  font-weight: 500;
  font-size: 1.1em;
}
footer {
  flex: none;
  justify-content: space-between;
  border-top: 1px solid var(--line);
  color: var(--muted);
  font-size: 0.86em;
  padding: 1em 1.45em;
}
@media (max-width: 1300px) {
  .queue-list {
    padding-inline: 0.65em;
  }
  .row-end {
    gap: 0.42em;
  }
  .row-end .wb-btn {
    padding-inline: 0.6em;
  }
}
</style>
