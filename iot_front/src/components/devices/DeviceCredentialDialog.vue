<script setup>
defineProps({
  modelValue: { type: Boolean, default: false },
  credential: { type: Object, default: () => ({}) }
})

defineEmits(['update:modelValue', 'closed', 'copy'])
</script>

<template>
  <ui-dialog
    :model-value="modelValue"
    title="设备凭证"
    width="min(520px, 92vw)"
    @update:model-value="$emit('update:modelValue', $event)"
    @closed="$emit('closed')"
  >
    <ui-alert title="密钥只显示这一次，请立即复制并安全保存。" type="warning" :closable="false" />
    <ui-descriptions class="top-gap" :column="1" border
      ><ui-descriptions-item label="接入密钥"
        ><code>{{ credential.accessKey }}</code></ui-descriptions-item
      ><ui-descriptions-item label="设备密钥"
        ><code class="break-all">{{ credential.secret }}</code></ui-descriptions-item
      ></ui-descriptions
    >
    <template #footer
      ><ui-button @click="$emit('update:modelValue', false)">关闭</ui-button
      ><ui-button type="primary" @click="$emit('copy')">复制凭证</ui-button></template
    >
  </ui-dialog>
</template>

<style scoped>
.top-gap {
  margin-top: var(--space-3);
}
</style>
