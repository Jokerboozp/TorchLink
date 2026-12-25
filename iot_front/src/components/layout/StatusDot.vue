<script setup>
defineProps({
  tone: { type: String, default: 'neutral' },
  label: { type: String, default: '' }
})
</script>

<template>
  <span class="status-dot" :class="`status-dot--${tone}`"
    ><i aria-hidden="true" /><slot>{{ label }}</slot></span
  >
</template>

<style scoped>
.status-dot {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 2px 9px;
  border: 1px solid var(--border-strong);
  border-radius: 999px;
  background: var(--surface-muted);
  color: var(--text-secondary);
  font-size: 12px;
  font-weight: 600;
  line-height: 1.5;
  white-space: nowrap;
}
.status-dot i {
  width: 7px;
  height: 7px;
  flex: none;
  background: var(--neutral-dot);
  border-radius: 50%;
}
.status-dot--success {
  background: var(--success-soft);
  border-color: var(--success-border);
  color: var(--success-text);
}
.status-dot--success i {
  background: var(--success);
}
.status-dot--warning {
  background: var(--warning-soft);
  border-color: var(--warning-border);
  color: var(--warning-text);
}
.status-dot--warning i {
  background: var(--warning);
}
.status-dot--danger {
  background: var(--danger-soft);
  border-color: var(--danger-border);
  color: var(--danger-text);
}
.status-dot--danger i {
  background: var(--danger);
}
.status-dot--info {
  background: var(--info-soft);
  border-color: var(--info-border);
  color: var(--info-text);
}
.status-dot--info i {
  background: var(--info);
}
.status-dot--neutral {
  background: var(--surface-muted);
  border-color: var(--border-strong);
  color: var(--text-secondary);
}
</style>
