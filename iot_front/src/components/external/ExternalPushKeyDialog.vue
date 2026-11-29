<script setup>
import { externalBase } from '../../externalDataApi'

defineProps({
  modelValue: { type: Boolean, default: false },
  busy: { type: Boolean, default: false },
  keyResult: { type: Object, default: null },
  receiveEndpoint: { type: Object, default: null },
  receiveHint: { type: String, default: '' },
  canRotateKey: { type: Boolean, default: false }
})

defineEmits(['update:modelValue', 'copy', 'rotate'])
</script>

<template>
  <ui-dialog
    :model-value="modelValue"
    title="推送接收设置"
    width="min(680px, 94vw)"
    :close-on-click-modal="!busy"
    :show-close="!busy"
    @update:model-value="$emit('update:modelValue', $event)"
  >
    <template v-if="keyResult"
      ><p class="intro">将此地址与认证方式交给对方配置回调。接收地址使用当前访问域名。</p>
      <h3>接收地址 · POST</h3>
      <pre>{{ keyResult.receiveUrl }}</pre>
      <ui-button @click="$emit('copy', keyResult.receiveUrl)">复制地址</ui-button>
      <h3>认证方式</h3>
      <p class="intro">{{ receiveHint }}</p>
      <template v-if="keyResult.key"
        ><p class="intro">新密钥仅在本次显示，请复制保存；关闭窗口后无法再次查看。</p>
        <pre>{{ keyResult.key }}</pre>
        <ui-button @click="$emit('copy', keyResult.key)">复制密钥</ui-button></template
      >
      <ui-button
        v-else-if="canRotateKey"
        v-permission="`POST ${externalBase}/endpoints/:id/rotate-key`"
        :loading="busy"
        @click="$emit('rotate', receiveEndpoint)"
        >{{ receiveEndpoint?.pushKeySet ? '轮换接收密钥' : '生成接收密钥' }}</ui-button
      >
    </template>
  </ui-dialog>
</template>

<style scoped>
.intro {
  font-size: 13px;
  color: var(--text-muted);
  line-height: 1.7;
  margin: 0 0 16px;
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
@media (max-width: 640px) {
  .intro {
    font-size: 12px;
  }
}
</style>
