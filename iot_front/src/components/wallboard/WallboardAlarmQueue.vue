<script setup>
import { computed, ref } from 'vue'
import { AlertTriangle, Check, Clock3, MapPin, ShieldCheck, Video } from '@lucide/vue'
import { alarmLevel, alarmStatuses, alarmType, label } from '../../labels'
import { alarmElapsedMs, alarmHeadline, alarmLocationText, formatElapsedMs, isSlaBreached } from '../../wallboard.js'

const props = defineProps({
  alarms: { type: Array, default: () => [] },
  focusAlarmId: { type: String, default: '' },
  nowMs: { type: Number, default: () => Date.now() },
  ackingId: { type: String, default: '' },
  camerasEnabled: { type: Boolean, default: false },
  sitesEnabled: { type: Boolean, default: true },
  canAck: { type: Boolean, default: false },
  realtimeLog: { type: Array, default: () => [] }
})

const emit = defineEmits(['select', 'ack', 'locate', 'watch-video', 'open-alarms'])

const filterMode = ref('all') // 'all' | 'high' | 'active'

const highCount = computed(
  () => props.alarms.filter(a => ['CRITICAL', 'HIGH'].includes(String(a.alarmLevel || '').toUpperCase())).length
)
const unackedCount = computed(() => props.alarms.filter(a => String(a.status || '').toUpperCase() === 'ACTIVE').length)

const filtered = computed(() => {
  if (filterMode.value === 'high') {
    return props.alarms.filter(a => ['CRITICAL', 'HIGH'].includes(String(a.alarmLevel || '').toUpperCase()))
  }
  if (filterMode.value === 'active') {
    return props.alarms.filter(a => String(a.status || '').toUpperCase() === 'ACTIVE')
  }
  return props.alarms
})

function levelClass(level) {
  const code = String(level || '').toUpperCase()
  if (code === 'CRITICAL') return 'is-critical'
  if (code === 'HIGH') return 'is-high'
  if (code === 'MEDIUM') return 'is-medium'
  return 'is-low'
}
</script>

<template>
  <div class="wb-queue">
    <div class="wb-queue__filters">
      <div class="wb-queue__tabs" role="tablist" aria-label="活动告警筛选">
        <button type="button" :class="{ active: filterMode === 'all' }" @click="filterMode = 'all'">
          全部 <b>{{ alarms.length }}</b>
        </button>
        <button type="button" :class="{ active: filterMode === 'high', 'has-alert': highCount > 0 }" @click="filterMode = 'high'">
          高危 <b>{{ highCount }}</b>
        </button>
        <button type="button" :class="{ active: filterMode === 'active' }" @click="filterMode = 'active'">
          待确认 <b>{{ unackedCount }}</b>
        </button>
      </div>
      <button type="button" class="wb-queue__more" @click="emit('open-alarms')">告警中心</button>
    </div>

    <div v-if="!alarms.length" class="wb-queue__calm">
      <div class="wb-radar-shield">
        <span class="wb-radar-shield__ring" aria-hidden="true" />
        <ShieldCheck class="wb-radar-shield__icon" />
      </div>
      <strong>当前无活动告警</strong>
      <p>全网消防监测点位运行平稳，新警情将自动置顶并触发联动。</p>

      <div v-if="realtimeLog.length" class="wb-queue__feed">
        <span class="wb-queue__feed-label">最近实时脉动</span>
        <ul>
          <li v-for="ev in realtimeLog.slice(0, 4)" :key="ev.id">
            <i :class="`dot-${ev.tone}`" />
            <span class="wb-queue__feed-text">{{ ev.text }}</span>
            <time>{{ ev.time }}</time>
          </li>
        </ul>
      </div>
    </div>

    <div v-else-if="!filtered.length" class="wb-queue__empty-filter">当前筛选条件下暂无匹配告警</div>

    <div v-else class="wb-queue__list">
      <article
        v-for="item in filtered"
        :key="item.alarmId"
        class="wb-acard"
        :class="[
          levelClass(item.alarmLevel),
          {
            'is-focus': focusAlarmId === item.alarmId,
            'is-breached': isSlaBreached(item, nowMs)
          }
        ]"
        tabindex="0"
        @click="emit('select', item.alarmId)"
        @keydown.enter.prevent="emit('select', item.alarmId)"
      >
        <div class="wb-acard__head">
          <span class="wb-acard__level" :class="levelClass(item.alarmLevel)">
            <AlertTriangle v-if="['CRITICAL', 'HIGH'].includes(String(item.alarmLevel || '').toUpperCase())" />
            {{ alarmLevel(item.alarmLevel) }}
          </span>
          <span class="wb-acard__status" :class="{ 'is-acked': item.status === 'ACKED' }">
            {{ label(alarmStatuses, item.status, item.status) }}
          </span>
          <span class="wb-acard__timer" :class="{ 'is-overdue': isSlaBreached(item, nowMs) }" title="告警已持续时长">
            <Clock3 />
            {{ formatElapsedMs(alarmElapsedMs(item, nowMs)) }}
          </span>
        </div>

        <div class="wb-acard__device" :title="item.deviceName || item.deviceId">
          {{ item.deviceName || item.deviceId }}
        </div>

        <p class="wb-acard__desc" :title="`${alarmType(item.alarmType)} · ${alarmHeadline(item)}`">
          <b>{{ alarmType(item.alarmType) }}</b> · {{ alarmHeadline(item) }}
        </p>

        <div v-if="alarmLocationText(item)" class="wb-acard__loc" :title="alarmLocationText(item)">
          <MapPin />
          <span>{{ alarmLocationText(item) }}</span>
        </div>

        <div class="wb-acard__foot" @click.stop>
          <span v-if="isSlaBreached(item, nowMs)" class="wb-acard__sla-flag">超 3 分钟 SLA</span>
          <span v-else-if="Number(item.triggerCount) > 1" class="wb-acard__repeat">累计 {{ item.triggerCount }} 次</span>
          <span v-else class="wb-acard__id">{{ item.deviceId }}</span>

          <div class="wb-acard__ops">
            <button
              v-if="canAck && item.status === 'ACTIVE'"
              type="button"
              class="wb-op-btn is-ack"
              :disabled="ackingId === item.alarmId"
              title="一键确认接警"
              @click="emit('ack', item)"
            >
              <Check />{{ ackingId === item.alarmId ? '确认中' : '接警' }}
            </button>
            <button
              v-if="sitesEnabled && item.location?.floorId"
              type="button"
              class="wb-op-btn"
              title="平面图定位"
              @click="emit('locate', item)"
            >
              <MapPin />定位
            </button>
            <button
              v-if="camerasEnabled"
              type="button"
              class="wb-op-btn"
              title="查看联动视频"
              @click="emit('watch-video', item)"
            >
              <Video />视频
            </button>
          </div>
        </div>
      </article>
    </div>
  </div>
</template>

<style scoped>
.wb-queue {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-height: 0;
  flex: 1 1 auto;
}
.wb-queue__filters {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}
.wb-queue__tabs {
  display: inline-flex;
  gap: 4px;
}
.wb-queue__tabs button {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 3px 8px;
  border: 1px solid rgba(56, 189, 248, 0.2);
  border-radius: 4px;
  background: rgba(5, 14, 30, 0.65);
  color: #8ba5c6;
  font-size: 11px;
  cursor: pointer;
  transition: all 0.15s ease;
}
.wb-queue__tabs button b {
  font-variant-numeric: tabular-nums;
  font-weight: 600;
}
.wb-queue__tabs button.active {
  border-color: rgba(56, 189, 248, 0.65);
  background: rgba(56, 189, 248, 0.18);
  color: #e0f2fe;
}
.wb-queue__tabs button.has-alert:not(.active) {
  border-color: rgba(239, 68, 68, 0.45);
  color: #fca5a5;
}
.wb-queue__more {
  border: 0;
  background: transparent;
  color: #38bdf8;
  font-size: 11px;
  cursor: pointer;
  padding: 2px 4px;
}
.wb-queue__more:hover {
  color: #7dd3fc;
  text-decoration: underline;
}
.wb-queue__list {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 7px;
  padding-right: 3px;
  scrollbar-width: thin;
  scrollbar-color: rgba(56, 189, 248, 0.3) transparent;
}
.wb-queue__calm {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
  gap: 6px;
  padding: 14px 10px;
  border-radius: 8px;
  background: radial-gradient(circle at 50% 35%, rgba(16, 185, 129, 0.1), rgba(4, 12, 27, 0.4) 70%);
  border: 1px dashed rgba(16, 185, 129, 0.24);
}
.wb-radar-shield {
  position: relative;
  width: 50px;
  height: 50px;
  display: grid;
  place-items: center;
  margin-bottom: 2px;
}
.wb-radar-shield__ring {
  position: absolute;
  inset: 0;
  border-radius: 50%;
  border: 1px solid rgba(52, 211, 153, 0.45);
  animation: wb-calm-pulse 2.8s ease-out infinite;
}
@keyframes wb-calm-pulse {
  0% {
    transform: scale(0.76);
    opacity: 0.9;
  }
  100% {
    transform: scale(1.38);
    opacity: 0;
  }
}
.wb-radar-shield__icon {
  width: 28px;
  height: 28px;
  color: #34d399;
}
.wb-queue__calm strong {
  font-size: 14px;
  color: #d1fae5;
}
.wb-queue__calm p {
  margin: 0;
  font-size: 11px;
  color: #7e98ba;
  line-height: 1.5;
  max-width: 240px;
}
.wb-queue__feed {
  width: 100%;
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px solid rgba(56, 189, 248, 0.14);
  text-align: left;
}
.wb-queue__feed-label {
  display: block;
  font-size: 11px;
  color: #6e88ab;
  margin-bottom: 5px;
}
.wb-queue__feed ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 5px;
}
.wb-queue__feed li {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  color: #b7cae3;
}
.wb-queue__feed li i {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  flex-shrink: 0;
  background: #38bdf8;
}
.wb-queue__feed li i.dot-danger {
  background: #ef4444;
}
.wb-queue__feed li i.dot-success {
  background: #10b981;
}
.wb-queue__feed li i.dot-warning {
  background: #fbbf24;
}
.wb-queue__feed-text {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-queue__feed time {
  color: #6e88ab;
  font-variant-numeric: tabular-nums;
  flex-shrink: 0;
}
.wb-queue__empty-filter {
  padding: 28px 10px;
  text-align: center;
  color: #7e98ba;
  font-size: 12px;
}
.wb-acard {
  position: relative;
  padding: 9px 10px;
  border-radius: 7px;
  border: 1px solid rgba(56, 189, 248, 0.16);
  border-left: 3px solid #38bdf8;
  background: linear-gradient(135deg, rgba(11, 24, 48, 0.88), rgba(6, 15, 31, 0.82));
  cursor: pointer;
  display: grid;
  gap: 4px;
  transition: border-color 0.16s ease, background-color 0.16s ease, box-shadow 0.16s ease;
}
.wb-acard:hover {
  border-color: rgba(56, 189, 248, 0.45);
  background: linear-gradient(135deg, rgba(16, 34, 66, 0.92), rgba(8, 20, 42, 0.88));
}
.wb-acard.is-critical {
  border-left-color: #ff4d5a;
  background: linear-gradient(135deg, rgba(61, 14, 28, 0.56), rgba(9, 18, 36, 0.88));
}
.wb-acard.is-high {
  border-left-color: #fb923c;
}
.wb-acard.is-medium {
  border-left-color: #fbbf24;
}
.wb-acard.is-focus {
  border-color: #38bdf8;
  box-shadow: 0 0 0 1px rgba(56, 189, 248, 0.35), inset 0 0 18px rgba(56, 189, 248, 0.12);
}
.wb-acard.is-critical.is-focus {
  border-color: #ff4d5a;
  box-shadow: 0 0 0 1px rgba(255, 77, 90, 0.45), inset 0 0 20px rgba(255, 77, 90, 0.14);
}
.wb-acard__head {
  display: flex;
  align-items: center;
  gap: 5px;
}
.wb-acard__level {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 1px 6px;
  border-radius: 3px;
  font-size: 10px;
  font-weight: 700;
  letter-spacing: 0.02em;
}
.wb-acard__level svg {
  width: 11px;
  height: 11px;
}
.wb-acard__level.is-critical {
  background: rgba(255, 77, 90, 0.24);
  color: #ff8a93;
  border: 1px solid rgba(255, 77, 90, 0.45);
}
.wb-acard__level.is-high {
  background: rgba(251, 146, 60, 0.22);
  color: #fdba74;
  border: 1px solid rgba(251, 146, 60, 0.4);
}
.wb-acard__level.is-medium {
  background: rgba(251, 191, 36, 0.18);
  color: #fde047;
  border: 1px solid rgba(251, 191, 36, 0.36);
}
.wb-acard__level.is-low {
  background: rgba(56, 189, 248, 0.16);
  color: #7dd3fc;
  border: 1px solid rgba(56, 189, 248, 0.3);
}
.wb-acard__status {
  padding: 1px 5px;
  border-radius: 3px;
  font-size: 10px;
  background: rgba(239, 68, 68, 0.14);
  color: #fca5a5;
}
.wb-acard__status.is-acked {
  background: rgba(245, 158, 11, 0.16);
  color: #fcd34d;
}
.wb-acard__timer {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  font-size: 11px;
  color: #8ba5c6;
  font-variant-numeric: tabular-nums;
}
.wb-acard__timer svg {
  width: 11px;
  height: 11px;
}
.wb-acard__timer.is-overdue {
  color: #ff6b78;
  font-weight: 700;
}
.wb-acard__device {
  font-size: 13px;
  font-weight: 600;
  color: #f1f5f9;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-acard__desc {
  margin: 0;
  font-size: 11.5px;
  color: #b7cae3;
  line-height: 1.4;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.wb-acard__desc b {
  color: #e2e8f0;
  font-weight: 600;
}
.wb-acard__loc {
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 11px;
  color: #7e98ba;
}
.wb-acard__loc svg {
  width: 11px;
  height: 11px;
  flex-shrink: 0;
  color: #38bdf8;
}
.wb-acard__loc span {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-acard__foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  margin-top: 2px;
  padding-top: 5px;
  border-top: 1px dashed rgba(56, 189, 248, 0.14);
}
.wb-acard__sla-flag {
  font-size: 10px;
  font-weight: 700;
  color: #ff6b78;
  background: rgba(255, 77, 90, 0.16);
  border: 1px solid rgba(255, 77, 90, 0.35);
  padding: 1px 5px;
  border-radius: 3px;
}
.wb-acard__repeat {
  font-size: 10px;
  color: #fbbf24;
}
.wb-acard__id {
  font-size: 10px;
  color: #647c9e;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100px;
}
.wb-acard__ops {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}
.wb-op-btn {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 2px 6px;
  border-radius: 4px;
  border: 1px solid rgba(56, 189, 248, 0.28);
  background: rgba(14, 165, 233, 0.12);
  color: #bae6fd;
  font-size: 10.5px;
  cursor: pointer;
  transition: all 0.15s ease;
}
.wb-op-btn svg {
  width: 11px;
  height: 11px;
}
.wb-op-btn:hover:not(:disabled) {
  border-color: #38bdf8;
  background: rgba(56, 189, 248, 0.25);
  color: #fff;
}
.wb-op-btn.is-ack {
  border-color: rgba(16, 185, 129, 0.45);
  background: rgba(16, 185, 129, 0.18);
  color: #6ee7b7;
}
.wb-op-btn.is-ack:hover:not(:disabled) {
  border-color: #34d399;
  background: rgba(16, 185, 129, 0.3);
  color: #ecfdf5;
}
.wb-op-btn:disabled {
  opacity: 0.55;
  cursor: wait;
}
</style>
