<script setup>
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Activity, Loader2, RefreshCw } from '@lucide/vue'
import { PopoverContent, PopoverPortal, PopoverRoot, PopoverTrigger } from 'reka-ui'
import { api } from '../api'
import { can } from '../permissions'
import { confirmed } from '../deleteAction'
import { UiMessage } from '../ui/feedback.js'

const open = ref(false)
const items = ref([])
const loading = ref(false)
const error = ref('')
const stopping = ref(new Set())
const now = ref(Date.now())
const clockOffset = ref(0)
const canStop = computed(() => can('POST /api/v1/ai/runs/:id/stop'))
const labels = { queued: '排队中', starting: '启动中', running: '运行中', stopping: '正在停止', stop_failed: '停止失败' }

let disposed = false
let request = null
let pollTimer = 0
let ticker = 0

function syncTicker() {
  if (!disposed && items.value.length) {
    if (!ticker) ticker = setInterval(() => (now.value = Date.now()), 1000)
  } else {
    clearInterval(ticker)
    ticker = 0
  }
}

function schedulePoll() {
  clearTimeout(pollTimer)
  if (disposed || (typeof document !== 'undefined' && document.hidden)) return
  // 展开面板或存在运行中任务时每 3 秒自动刷新，空闲时每 10 秒检查一次。
  const delay = open.value || items.value.length > 0 ? 3000 : 10000
  pollTimer = setTimeout(() => void loadRuns(), delay)
}

async function loadRuns(manual = false) {
  if (disposed) return
  if (loading.value && !manual) return
  request?.abort()
  loading.value = true
  request = new AbortController()
  try {
    const result = await api('/api/v1/ai/runs', { signal: request.signal })
    if (disposed) return
    const clientNow = Date.now()
    if (Number.isFinite(Number(result.serverTime)) && Number(result.serverTime) > 0) {
      clockOffset.value = Number(result.serverTime) - clientNow
    }
    items.value = result.items || []
    now.value = clientNow
    error.value = ''
    syncTicker()
  } catch (e) {
    if (!disposed && e?.name !== 'AbortError') {
      error.value = e?.message || '运行列表读取失败'
    }
  } finally {
    loading.value = false
    schedulePoll()
  }
}

async function stopRun(row) {
  if (!canStop.value || stopping.value.has(row.runId) || ['stopping', 'stop_failed'].includes(row.status)) return
  if (
    !(await confirmed(
      `强制停止“${row.workflowName || row.workflowId}”会中断当前执行，尚未完成的结果不会生成。确定停止吗？`,
      '强制停止工作流',
      { type: 'warning', confirmButtonText: '强制停止', cancelButtonText: '取消' }
    ))
  ) {
    return
  }
  if (disposed) return
  stopping.value = new Set([...stopping.value, row.runId])
  try {
    await api(`/api/v1/ai/runs/${encodeURIComponent(row.runId)}/stop`, { method: 'POST' })
    row.status = 'stopping'
    UiMessage.success('停止请求已提交')
    await loadRuns(true)
  } catch (e) {
    if (e?.status === 404) {
      UiMessage.info('该工作流已结束')
      await loadRuns(true)
    } else {
      UiMessage.error(e?.message || '停止请求失败，请稍后重试')
    }
  } finally {
    const pending = new Set(stopping.value)
    pending.delete(row.runId)
    stopping.value = pending
  }
}

function elapsed(row) {
  const seconds = Math.max(0, Math.floor((now.value + clockOffset.value - row.startedAt) / 1000))
  return seconds < 60 ? `${seconds} 秒` : `${Math.floor(seconds / 60)} 分 ${seconds % 60} 秒`
}

function onVisibilityChange() {
  if (document.hidden) clearTimeout(pollTimer)
  else void loadRuns()
}

watch(open, isOpen => {
  if (isOpen) void loadRuns(true)
  else schedulePoll()
})

onMounted(() => {
  void loadRuns()
  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', onVisibilityChange)
  }
})

onUnmounted(() => {
  disposed = true
  request?.abort()
  clearTimeout(pollTimer)
  clearInterval(ticker)
  if (typeof document !== 'undefined') {
    document.removeEventListener('visibilitychange', onVisibilityChange)
  }
})
</script>

<template>
  <PopoverRoot v-model:open="open">
    <PopoverTrigger as-child>
      <button
        class="topbar-button topbar-workflow-btn"
        :class="{ 'is-active': items.length > 0 }"
        type="button"
        aria-label="查看运行中的 AI 工作流"
        :title="items.length ? `${items.length} 个 AI 工作流运行中` : '查看运行中的 AI 工作流'"
      >
        <Loader2 v-if="items.length > 0" class="ui-spin" />
        <Activity v-else />
        <span>{{ items.length > 0 ? `工作流 ${items.length}` : '工作流' }}</span>
      </button>
    </PopoverTrigger>
    <PopoverPortal>
      <PopoverContent class="workflow-popover" side="bottom" align="end" :side-offset="8">
        <div class="workflow-popover__head">
          <div>
            <strong>运行中的 AI 工作流</strong>
            <small>实时刷新 · {{ items.length }} 个任务</small>
          </div>
          <ui-button size="small" :loading="loading" @click="loadRuns(true)"><RefreshCw />刷新</ui-button>
        </div>

        <ui-alert v-if="error" :title="error" type="error" :closable="false" show-icon class="workflow-popover__alert" />

        <div v-if="items.length" class="workflow-popover__list">
          <article v-for="row in items" :key="row.runId" class="workflow-popover__item">
            <div class="workflow-popover__item-top">
              <strong :title="row.workflowName || row.workflowId">{{ row.workflowName || row.workflowId }}</strong>
              <ui-tag :type="row.status === 'stopping' ? 'warning' : row.status === 'stop_failed' ? 'danger' : 'primary'" size="small">
                {{ labels[row.status] || row.status }}
              </ui-tag>
            </div>
            <div class="workflow-popover__meta">
              <span>{{ row.actor || '系统' }}</span>
              <span>·</span>
              <span>{{ row.model || '默认模型' }}</span>
              <span>·</span>
              <span class="workflow-popover__elapsed">{{ elapsed(row) }}</span>
            </div>
            <div v-if="canStop" class="workflow-popover__actions">
              <small class="workflow-popover__id">{{ row.runId }}</small>
              <ui-button
                size="small"
                type="danger"
                plain
                :loading="stopping.has(row.runId)"
                :disabled="['stopping', 'stop_failed'].includes(row.status)"
                @click="stopRun(row)"
              >
                {{ row.status === 'stopping' ? '正在停止' : row.status === 'stop_failed' ? '停止失败' : '强制停止' }}
              </ui-button>
            </div>
          </article>
        </div>
        <div v-else class="workflow-popover__empty">当前没有运行中的 AI 工作流</div>
      </PopoverContent>
    </PopoverPortal>
  </PopoverRoot>
</template>

<style scoped>
.topbar-workflow-btn.is-active {
  color: var(--primary-text);
  background: var(--primary-soft);
  border-color: var(--primary-border);
}
</style>

<style>
.workflow-popover {
  z-index: 2100;
  width: min(380px, calc(100vw - 24px));
  padding: 12px 14px;
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-lg);
  background: var(--surface-elevated);
  color: var(--text);
  box-shadow: var(--shadow-lg);
}
.workflow-popover__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--border);
}
.workflow-popover__head strong {
  display: block;
  color: var(--text-strong);
  font-size: 13px;
}
.workflow-popover__head small {
  color: var(--text-muted);
  font-size: 11px;
}
.workflow-popover__alert {
  margin-top: 10px;
}
.workflow-popover__list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-height: 320px;
  margin-top: 10px;
  overflow-y: auto;
}
.workflow-popover__item {
  padding: 9px 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface-inset);
}
.workflow-popover__item-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.workflow-popover__item-top strong {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-strong);
  font-size: 13px;
}
.workflow-popover__meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
  margin-top: 5px;
  color: var(--text-muted);
  font-size: 12px;
}
.workflow-popover__elapsed {
  color: var(--primary-text);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}
.workflow-popover__actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-top: 8px;
  padding-top: 7px;
  border-top: 1px dashed var(--border);
}
.workflow-popover__id {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-muted);
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 11px;
}
.workflow-popover__empty {
  padding: 24px 12px;
  text-align: center;
  color: var(--text-muted);
  font-size: 13px;
}
</style>
