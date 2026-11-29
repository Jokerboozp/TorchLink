<script setup>
import { formatTime, pretty } from '../../api'
import StatusDot from '../layout/StatusDot.vue'

defineProps({
  modelValue: { type: Boolean, default: false },
  loading: { type: Boolean, default: false },
  error: { type: String, default: '' },
  detail: { type: Object, default: null },
  retryCurrentMapping: { type: Boolean, default: false },
  canRetry: { type: Boolean, default: false },
  busy: { type: Boolean, default: false },
  stateLabel: { type: String, default: '—' },
  stateTone: { type: String, default: 'neutral' }
})

defineEmits(['update:modelValue', 'update:retryCurrentMapping', 'retry'])
</script>

<template>
  <ui-dialog
    :model-value="modelValue"
    title="接收记录详情"
    width="min(1120px, 96vw)"
    @update:model-value="$emit('update:modelValue', $event)"
  >
    <p v-if="loading">正在读取详情…</p>
    <p v-if="error" class="failure" role="alert">{{ error }}</p>
    <template v-if="detail"
      ><div class="detail-meta">
        <StatusDot :label="stateLabel" :tone="stateTone" /><span>接收时间 {{ formatTime(detail.entry?.createdAt) }}</span
        ><span>规则修订 {{ detail.entry?.body?.configRevision }}</span>
      </div>
      <p v-if="detail.entry?.body?.error" class="failure">{{ detail.entry.body.error }}</p>
      <div class="raw-grid">
        <section>
          <h3>接收原文</h3>
          <pre>{{ pretty(detail.entry?.body?.raw) }}</pre>
        </section>
        <section>
          <h3>转换结果</h3>
          <pre>{{ pretty(detail.entry?.body?.event || {}) }}</pre>
        </section>
      </div>
      <details>
        <summary>关联结果与接收信息</summary>
        <pre>{{
          pretty({
            deviceId: detail.entry?.body?.deviceId,
            cameraId: detail.entry?.body?.cameraId,
            messageId: detail.entry?.body?.messageId,
            alarmId: detail.entry?.body?.alarmId,
            receipt: detail.receipt
          })
        }}</pre>
      </details>
      <div v-if="canRetry" class="retry-row">
        <ui-checkbox :model-value="retryCurrentMapping" @update:model-value="$emit('update:retryCurrentMapping', $event)"
          >使用当前字段规则重新转换</ui-checkbox
        ><ui-button :loading="busy" @click="$emit('retry')">重试此记录</ui-button>
      </div>
    </template>
  </ui-dialog>
</template>

<style scoped>
.failure {
  color: var(--danger-text);
  overflow-wrap: anywhere;
}
.raw-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  gap: 16px;
}
.raw-grid section {
  min-width: 0;
}
pre {
  color: var(--text);
  max-height: 380px;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  background: var(--surface-muted, var(--surface));
  padding: 12px;
  border: 1px solid var(--border);
  border-radius: 8px;
  font-size: 12px;
  line-height: 1.6;
}
h3 {
  font-size: 13px;
  margin: 16px 0 8px;
}
.detail-meta,
.retry-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 16px;
  font-size: 12px;
}
.retry-row {
  justify-content: flex-end;
  margin-top: 18px;
}
summary {
  cursor: pointer;
  color: var(--text-muted);
  font-size: 13px;
  margin-top: 16px;
}
@media (max-width: 640px) {
  .raw-grid {
    grid-template-columns: 1fr;
  }
}
</style>
