<script setup>
import { computed, ref } from 'vue'
import { AlertTriangle, Check, Clock3, MapPin, ShieldCheck, Video } from '@lucide/vue'
import { alarmLevel, alarmStatuses, alarmType, label } from '../../labels'
import { alarmElapsedMs, alarmHeadline, alarmLocationText, formatElapsedMs, isActiveStatus, isHighLevel, isSlaBreached } from '../../wallboard.js'

const props = defineProps({
  alarms: { type: Array, default: () => [] },
  totalCount: { type: Number, default: 0 },
  focusAlarmId: { type: String, default: '' },
  nowMs: { type: Number, default: () => Date.now() },
  ackingId: { type: String, default: '' },
  camerasEnabled: { type: Boolean, default: false },
  sitesEnabled: { type: Boolean, default: true },
  canAck: { type: Boolean, default: false },
  canOpenAlarms: { type: Boolean, default: true },
  realtimeLog: { type: Array, default: () => [] }
})

const emit = defineEmits(['select', 'ack', 'locate', 'watch-video', 'open-alarms'])

const filterMode = ref('all')

const LEVEL_CLASSES = { CRITICAL: 'is-critical', HIGH: 'is-high', MEDIUM: 'is-medium' }

const cards = computed(() =>
  props.alarms.map(raw => {
    const code = String(raw.alarmLevel || '').toUpperCase()
    const typeText = alarmType(raw.alarmType)
    const headline = alarmHeadline(raw)
    return {
      raw,
      id: raw.alarmId,
      deviceLabel: raw.deviceName || raw.deviceId,
      levelClass: LEVEL_CLASSES[code] || 'is-low',
      levelText: alarmLevel(raw.alarmLevel),
      isHigh: isHighLevel(code),
      isActive: isActiveStatus(raw.status),
      statusText: label(alarmStatuses, raw.status, raw.status),
      typeText,
      headline,
      descTitle: `${typeText} · ${headline}`,
      location: alarmLocationText(raw)
    }
  })
)

const counts = computed(() => {
  let high = 0
  let unacked = 0
  for (const c of cards.value) {
    if (c.isHigh) high++
    if (c.isActive) unacked++
  }
  return { high, unacked }
})

const filtered = computed(() => {
  if (filterMode.value === 'high') return cards.value.filter(c => c.isHigh)
  if (filterMode.value === 'active') return cards.value.filter(c => c.isActive)
  return cards.value
})

const timedCards = computed(() =>
  filtered.value.map(card => ({
    ...card,
    breached: isSlaBreached(card.raw, props.nowMs),
    elapsed: formatElapsedMs(alarmElapsedMs(card.raw, props.nowMs))
  }))
)
</script>

<template>
  <div class="wb-queue">
    <div class="wb-queue__filters">
      <div class="wb-queue__tabs" role="tablist" aria-label="活动告警筛选">
        <button
          type="button"
          :class="{ active: filterMode === 'all' }"
          :title="totalCount > alarms.length ? `当前仅展示优先级最高的 ${alarms.length} 条，共 ${totalCount} 条活动告警` : undefined"
          @click="filterMode = 'all'"
        >
          全部 <b>{{ totalCount > alarms.length ? `${alarms.length}/${totalCount}` : alarms.length }}</b>
        </button>
        <button type="button" :class="{ active: filterMode === 'high', 'has-alert': counts.high > 0 }" @click="filterMode = 'high'">
          高危 <b>{{ counts.high }}</b>
        </button>
        <button type="button" :class="{ active: filterMode === 'active' }" @click="filterMode = 'active'">
          待确认 <b>{{ counts.unacked }}</b>
        </button>
      </div>
      <button v-if="canOpenAlarms" type="button" class="wb-queue__more" @click="emit('open-alarms')">告警中心</button>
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
        v-for="card in timedCards"
        :key="card.id"
        class="wb-acard"
        :class="[card.levelClass, { 'is-focus': focusAlarmId === card.id, 'is-breached': card.breached }]"
        tabindex="0"
        @click="emit('select', card.id)"
        @keydown.enter.prevent="emit('select', card.id)"
      >
        <div class="wb-acard__head">
          <span class="wb-acard__level" :class="card.levelClass">
            <AlertTriangle v-if="card.isHigh" />
            {{ card.levelText }}
          </span>
          <span class="wb-acard__status" :class="{ 'is-acked': !card.isActive }">{{ card.statusText }}</span>
          <span class="wb-acard__timer" :class="{ 'is-overdue': card.breached }" title="告警已持续时长">
            <Clock3 />
            {{ card.elapsed }}
          </span>
        </div>

        <div class="wb-acard__device" :title="card.deviceLabel">{{ card.deviceLabel }}</div>

        <p class="wb-acard__desc" :title="card.descTitle">
          <b>{{ card.typeText }}</b> · {{ card.headline }}
        </p>

        <div v-if="card.location" class="wb-acard__loc" :title="card.location">
          <MapPin />
          <span>{{ card.location }}</span>
        </div>

        <div class="wb-acard__foot" @click.stop>
          <span v-if="card.breached" class="wb-acard__sla-flag">超 3 分钟 SLA</span>
          <span v-else-if="Number(card.raw.triggerCount) > 1" class="wb-acard__repeat">累计 {{ card.raw.triggerCount }} 次</span>
          <span v-else class="wb-acard__id">{{ card.raw.deviceId }}</span>

          <div class="wb-acard__ops">
            <button
              v-if="canAck && card.isActive"
              type="button"
              class="wb-op-btn is-ack"
              :disabled="ackingId === card.id"
              title="一键确认接警"
              @click="emit('ack', card.raw)"
            >
              <Check />{{ ackingId === card.id ? '确认中' : '接警' }}
            </button>
            <button
              v-if="sitesEnabled && card.raw.location?.floorId"
              type="button"
              class="wb-op-btn"
              title="平面图定位"
              @click="emit('locate', card.raw)"
            >
              <MapPin />定位
            </button>
            <button
              v-if="camerasEnabled"
              type="button"
              class="wb-op-btn"
              title="查看联动视频"
              @click="emit('watch-video', card.raw)"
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
