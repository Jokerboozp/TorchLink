<script setup>
// 按设备名称或编号搜索并选择一台设备，值为设备编号；用于列表的设备筛选。
import RemoteFilterSelect from './RemoteFilterSelect.vue'

defineProps({
  modelValue: { type: String, default: '' },
  placeholder: { type: String, default: '按设备名称或编号筛选，可直接输入编号' }
})
const emit = defineEmits(['update:modelValue', 'change'])
const mapDevice = row => ({
  label: `${row.device?.name || row.device?.id}（${row.device?.id}）`,
  value: row.device?.id
})
</script>

<template>
  <RemoteFilterSelect
    class="device-filter-select"
    :model-value="modelValue"
    :placeholder="placeholder"
    aria-label="设备筛选"
    endpoint="/api/v1/device-registry"
    :permission="['menu:devices', 'menu:alarms', 'menu:raw', 'menu:inspection', 'menu:integration', 'menu:cameras']"
    :map-item="mapDevice"
    @update:model-value="v => emit('update:modelValue', v)"
    @change="v => emit('change', v)"
  />
</template>
