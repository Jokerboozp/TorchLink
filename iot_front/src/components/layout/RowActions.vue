<script setup>
import { computed } from 'vue'
import { MoreHorizontal } from '@lucide/vue'
import { can } from '../../permissions'

// actions: [{ key, label, onClick, permission?, type?: 'danger', disabled?, hidden?, loading? }]
const props = defineProps({
  actions: { type: Array, default: () => [] },
  inline: { type: Number, default: 2 },
  bar: Boolean
})
const visible = computed(() => props.actions.filter(action => !action.hidden && (!action.permission || can(action.permission))))
const shown = computed(() => (visible.value.length <= props.inline + 1 ? visible.value : visible.value.slice(0, props.inline)))
const folded = computed(() => visible.value.slice(shown.value.length))

function run(key) {
  const action = folded.value.find(item => item.key === key)
  if (action && !action.disabled) action.onClick?.()
}
</script>

<template>
  <div class="row-actions" :class="{ 'row-actions--bar': bar }">
    <ui-button
      v-for="(action, idx) in shown"
      :key="action.key"
      size="small"
      :text="bar"
      :plain="!bar && (action.type === 'danger' || idx === 0)"
      :type="action.type === 'danger' ? 'danger' : idx === 0 ? 'primary' : 'default'"
      :class="['row-actions__btn', !bar && idx > 0 && action.type !== 'danger' && 'row-actions__secondary']"
      :disabled="action.disabled"
      :loading="action.loading"
      @click="action.onClick?.()"
      >{{ action.label }}</ui-button
    >
    <ui-dropdown v-if="folded.length" @command="run">
      <ui-button
        size="small"
        :text="bar"
        class="row-actions__more"
        :class="{ 'row-actions__secondary': !bar }"
        aria-label="更多操作"
        title="更多操作"
        >更多<MoreHorizontal
      /></ui-button>
      <template #dropdown>
        <ui-dropdown-menu>
          <ui-dropdown-item v-for="action in folded" :key="action.key" :command="action.key" :disabled="action.disabled">
            <span :class="{ 'row-actions__danger': action.type === 'danger' }">{{ action.label }}</span>
          </ui-dropdown-item>
        </ui-dropdown-menu>
      </template>
    </ui-dropdown>
  </div>
</template>

<style scoped>
.row-actions {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  flex-wrap: nowrap;
  gap: 6px;
  white-space: nowrap;
}
.row-actions :deep(.ui-button) {
  height: 26px;
  min-height: 26px;
  padding: 0 9px;
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
}
.row-actions :deep(.row-actions__secondary) {
  color: var(--text-secondary);
  background: var(--surface);
  border-color: var(--border-strong);
}
.row-actions :deep(.row-actions__more) {
  padding: 0 8px;
}
.row-actions :deep(.row-actions__secondary:hover:not(:disabled)) {
  color: var(--primary-text);
  background: var(--primary-soft);
  border-color: var(--primary-border);
}
.row-actions--bar {
  display: grid;
  grid-auto-flow: column;
  grid-auto-columns: 1fr;
  gap: 0;
}
.row-actions--bar > * + * {
  border-left: 1px solid var(--border-strong);
}
.row-actions--bar :deep(.ui-button) {
  width: 100%;
  height: 40px;
  padding: 0 var(--space-1);
  border-radius: 0;
  font-size: var(--font-size-md);
}
.row-actions--bar :deep(.ui-button:focus-visible) {
  outline: 2px solid var(--primary);
  outline-offset: -2px;
}
.row-actions__danger {
  color: var(--danger-text);
}
</style>
