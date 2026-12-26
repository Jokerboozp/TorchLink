<script setup>
// 按设备模板名称或标识搜索并选择一个模板，值为模板标识；用于列表筛选和表单中的模板选择。
import RemoteFilterSelect from './RemoteFilterSelect.vue'

defineProps({
  modelValue: { type: String, default: '' },
  placeholder: { type: String, default: '按模板名称或标识筛选，可直接输入标识' },
  custom: { type: Boolean, default: true }
})
const emit = defineEmits(['update:modelValue', 'change'])
const mapProduct = row => ({
  label: `${row.name || row.id}（${row.id}）`,
  value: row.id
})
</script>

<template>
  <RemoteFilterSelect
    class="product-filter-select"
    :model-value="modelValue"
    :placeholder="placeholder"
    aria-label="设备模板筛选"
    endpoint="/api/v1/products"
    :permission="['menu:products', 'menu:devices', 'menu:protocols', 'menu:integration', 'menu:rules', 'menu:knowledge', 'menu:raw']"
    :custom="custom"
    :map-item="mapProduct"
    @update:model-value="v => emit('update:modelValue', v)"
    @change="v => emit('change', v)"
  />
</template>
