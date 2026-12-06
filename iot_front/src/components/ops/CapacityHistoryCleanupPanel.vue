<script setup>
import { RefreshCw } from '@lucide/vue'
import { formatTime } from '../../api'
import {
  cleanupCountItems,
  cleanupCountText,
  cleanupRuntimeItems,
  historyCleanupHasTargets,
  historyCleanupProgress,
  historyCleanupResultText,
  historyCleanupWarnings
} from '../../ops/capacity'

defineProps({
  environment: { type: String, default: '' },
  historyJob: { type: Object, default: null },
  historyPreview: { type: Object, default: null },
  historyDialog: { type: Boolean, default: false },
  historyLoading: { type: Boolean, default: false },
  historyError: { type: String, default: '' },
  historyPending: { type: Boolean, default: false },
  historyRunning: { type: Boolean, default: false },
  historyCleaning: { type: Boolean, default: false },
  historyReady: { type: Boolean, default: false },
  historyAvailable: { type: Boolean, default: false },
  cleanupBlocked: { type: Boolean, default: false },
  activeRunId: { type: String, default: '' },
  cleaningRunId: { type: String, default: '' },
  busy: { type: String, default: '' }
})

defineEmits(['update:historyDialog', 'refresh', 'preview', 'confirm'])
</script>

<template>
  <section class="cap-history surface-panel">
    <div class="cap-history-toolbar">
      <div>
        <strong>测试数据</strong>
        <p class="cap-sub">一次清理全部已结束的运行，以及容量测试专用产品下的设备、报文、告警和测试任务。</p>
      </div>
      <div class="cap-history-actions">
        <ui-button size="small" :loading="historyLoading" @click="$emit('refresh')"><RefreshCw />刷新状态</ui-button>
        <ui-button
          size="small"
          type="danger"
          :loading="busy === 'history-preview'"
          :disabled="!historyAvailable || !historyReady || cleanupBlocked || Boolean(busy)"
          @click="$emit('preview')"
          >{{ historyJob?.status === 'FAILED' ? '重新预览并重试' : '清理全部测试数据' }}</ui-button
        >
      </div>
    </div>
    <p v-if="historyError" class="cap-sub cap-sub--danger" role="alert">{{ historyError }}</p>
    <div v-if="historyJob || historyPending" class="cap-history-result" aria-live="polite">
      <strong>{{ historyPending ? '正在确认后台清理任务' : historyCleanupResultText(historyJob) }}</strong>
      <p v-if="historyJob?.environment" class="cap-sub">
        清理环境：{{ historyJob.environment === 'self' ? '本平台' : historyJob.environment }}
      </p>
      <p v-if="historyJob?.phase" class="cap-sub">{{ historyJob.phase }}</p>
      <template v-if="historyCleanupProgress(historyJob) != null">
        <ui-progress :percentage="historyCleanupProgress(historyJob)" :stroke-width="6" :show-text="false" />
        <p class="cap-sub">实际处理 {{ cleanupCountText(historyJob.processed) }} / {{ cleanupCountText(historyJob.total) }} 个运行或产品</p>
      </template>
      <p v-if="historyJob?.error" class="cap-sub cap-sub--danger">{{ historyJob.error }}</p>
      <p v-if="cleanupCountItems(historyJob?.counts).length" class="cap-sub">
        已清理：<span v-for="(item, index) in cleanupCountItems(historyJob.counts)" :key="item.key"
          >{{ index ? ' · ' : '' }}{{ item.label }} {{ cleanupCountText(item.value) }}</span
        >
      </p>
      <details v-if="cleanupRuntimeItems(historyJob?.counts).length">
        <summary>更多处理结果</summary>
        <p v-for="item in cleanupRuntimeItems(historyJob.counts)" :key="item.key" class="cap-sub">
          {{ item.label }}：{{ cleanupCountText(item.value) }}
        </p>
      </details>
      <p v-for="(warning, index) in historyCleanupWarnings(historyJob)" :key="index" class="cap-sub">{{ warning }}</p>
      <p v-if="historyJob?.updatedAt" class="cap-sub">后台更新时间：{{ formatTime(historyJob.updatedAt) }}</p>
    </div>
    <p v-if="historyCleaning && !historyRunning" class="cap-sub">其他清理任务正在后台执行，结束后可再次操作。</p>
  </section>

  <ui-dialog
    :model-value="historyDialog"
    title="确认清理全部测试数据"
    width="min(780px, 94vw)"
    :close-on-click-modal="false"
    @update:model-value="$emit('update:historyDialog', $event)"
  >
    <div class="cap-history-preview">
      <p v-if="historyError" class="cap-sub cap-sub--danger" role="alert">{{ historyError }}</p>
      <template v-if="historyPreview">
        <p class="cap-sub">清理环境：{{ environment === 'self' ? '本平台' : environment }}</p>
        <p>
          本次待清理：{{ cleanupCountText(historyPreview.runs) }} 次运行、{{
            cleanupCountText(historyPreview.products?.length || 0)
          }}
          个测试产品、{{ cleanupCountText(historyPreview.devices) }} 个设备、{{ cleanupCountText(historyPreview.rawMessages) }}
          条测试原文及关联数据。
        </p>
        <ul class="cap-history-items">
          <li v-for="item in historyPreview.products || []" :key="item.productId">
            <strong>{{ item.name || item.productId }}</strong>
            <p class="cap-sub">设备 {{ cleanupCountText(item.deviceCount) }} · 测试原文 {{ cleanupCountText(item.rawMessages) }}</p>
          </li>
        </ul>
        <p v-for="(warning, index) in historyPreview.warnings || []" :key="index" class="cap-sub">{{ warning }}</p>
        <p v-if="!historyCleanupHasTargets(historyPreview)" class="cap-sub">当前没有测试数据。</p>
        <p class="cap-sub">清理后无法恢复，需要保留的报告请先下载。</p>
      </template>
      <ui-button v-else size="small" :loading="busy === 'history-preview'" @click="$emit('preview')">重新预览</ui-button>
      <p v-if="activeRunId || cleaningRunId || cleanupBlocked" class="cap-sub">当前测试或清理结束后，请重新预览再确认。</p>
    </div>
    <template #footer
      ><ui-button :disabled="busy === 'history-start'" @click="$emit('update:historyDialog', false)">取消</ui-button
      ><ui-button
        type="danger"
        :loading="busy === 'history-start'"
        :disabled="
          !historyAvailable || cleanupBlocked || Boolean(activeRunId || cleaningRunId || busy) || !historyCleanupHasTargets(historyPreview)
        "
        @click="$emit('confirm')"
        >确认清理</ui-button
      ></template
    >
  </ui-dialog>
</template>

<style scoped>
.cap-history {
  margin-bottom: var(--space-4);
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
}
.cap-history-toolbar,
.cap-history-actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: var(--space-2);
}
.cap-history-result {
  display: grid;
  gap: 5px;
  margin-top: var(--space-3);
}
.cap-history-preview {
  max-height: 60vh;
  overflow: auto;
  overflow-wrap: anywhere;
}
.cap-history-items {
  list-style: none;
  margin: var(--space-3) 0;
  padding: 0;
}
.cap-history-items li {
  border-bottom: 1px solid var(--border);
  padding: var(--space-2) 0;
}
.cap-sub {
  color: var(--text-muted);
  font-size: 12px;
  margin-top: 2px;
}
.cap-sub--danger {
  color: var(--danger-text, #b91c1c);
}
</style>
