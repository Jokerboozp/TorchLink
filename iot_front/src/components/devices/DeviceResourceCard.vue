<script setup>
import { AlarmSmoke, Cpu, Droplets, Flame, Radio, Router, Zap } from '@lucide/vue'
import RowActions from '../layout/RowActions.vue'
import StatusDot from '../layout/StatusDot.vue'

defineProps({
  item: { type: Object, required: true },
  category: String,
  selected: Boolean,
  selectLabel: String,
  statusTone: String,
  statusLabel: String,
  actions: { type: Array, required: true },
  onOpen: Function
})
defineEmits(['select'])

function categoryIcon(category) {
  if (category === 'smoke_detector' || category === 'smoke') return AlarmSmoke
  if (category === 'electrical_fire') return Zap
  if (category === 'fire') return Flame
  if (category === 'water_pressure') return Droplets
  if (category === 'gateway') return Router
  if (category === 'sensor') return Radio
  return Cpu
}
</script>

<template>
  <article class="resource-card" :class="{ 'is-selected': selected, 'is-disabled': item.status === 'DISABLED' }">
    <header class="resource-card__head">
      <ui-checkbox :model-value="selected" :aria-label="selectLabel" @update:model-value="$emit('select', $event)" />
      <component :is="categoryIcon(category)" class="resource-card__icon" aria-hidden="true" />
      <component :is="onOpen ? 'button' : 'div'" class="resource-card__title" v-bind="onOpen ? { type: 'button', onClick: onOpen } : {}">
        <strong :title="item.name">{{ item.name }}</strong>
        <small :title="item.id">{{ item.id }}</small>
      </component>
      <StatusDot :tone="statusTone" :label="statusLabel" />
    </header>
    <dl class="resource-card__meta">
      <slot />
    </dl>
    <RowActions bar class="resource-card__actions" :actions="actions" />
  </article>
</template>

<style scoped>
.resource-card {
  display: flex;
  flex-direction: column;
  min-width: 0;
  background: var(--surface);
  border: 2px solid var(--border-strong);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-xs);
  transition:
    border-color 0.16s ease,
    box-shadow 0.16s ease;
}
.resource-card.is-disabled {
  border-left-color: var(--warning);
}
.resource-card:hover {
  border-color: var(--primary-hover);
  box-shadow: var(--shadow-sm);
}
.resource-card.is-selected {
  border-color: var(--primary);
  background: var(--primary-soft);
}
.resource-card__head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-4) var(--space-4) 0;
}
.resource-card__icon {
  flex: none;
  width: 42px;
  height: 42px;
  padding: var(--space-2);
  border-radius: var(--radius-md);
  background: var(--primary-soft);
  color: var(--primary-text);
}
.resource-card__title {
  flex: 1;
  min-width: 0;
  text-align: left;
}
button.resource-card__title {
  cursor: pointer;
}
.resource-card__title strong,
.resource-card__title small,
.resource-card__meta :slotted(.resource-card__ellipsis) {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.resource-card__title strong {
  color: var(--text-strong);
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
}
button.resource-card__title:hover strong {
  color: var(--primary-text);
  text-decoration: underline;
}
.resource-card__title small {
  color: var(--text-muted);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
}
.resource-card__meta {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  align-items: baseline;
  gap: 6px var(--space-4);
  padding: var(--space-3) var(--space-4) var(--space-4);
  overflow-wrap: anywhere;
}
.resource-card__meta :slotted(dt) {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
.resource-card__actions {
  margin-top: auto;
  border-top: 1px solid var(--border-strong);
  background: var(--surface-muted);
  border-radius: 0 0 var(--radius-md) var(--radius-md);
  overflow: hidden;
}
.resource-card__actions:empty {
  display: none;
}
@media (max-width: 359px) {
  .resource-card__icon {
    display: none;
  }
}
</style>
