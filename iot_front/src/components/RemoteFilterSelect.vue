<script setup lang="ts">
// 通用远程搜索下拉选择器，用于按名称或编号检索设备 / 设备模板。
import { onBeforeUnmount, ref, watch } from 'vue'
import { api, isAbort } from '../api'
import { useListLoader } from '../composables/useListLoader'
import { can } from '../permissions'

interface OptionItem {
  label: string
  value: string
}

const props = withDefaults(
  defineProps<{
    modelValue?: string
    placeholder?: string
    ariaLabel?: string
    endpoint: string
    permission: string | string[]
    custom?: boolean
    mapItem: (row: Record<string, any>) => OptionItem
  }>(),
  {
    modelValue: '',
    placeholder: '',
    ariaLabel: '',
    custom: true
  }
)

const emit = defineEmits<{
  'update:modelValue': [value: string]
  change: [value: string]
}>()

const options = ref<OptionItem[]>([])
const loading = ref(false)
const loader = useListLoader(loading)
let timer = 0

async function search(keyword: string) {
  if (!can(props.permission)) return
  try {
    const query = new URLSearchParams({ page: '1', pageSize: '20' })
    if (keyword.trim()) query.set('q', keyword.trim())
    const data = await loader.run((signal: AbortSignal) =>
      api(`${props.endpoint}${props.endpoint.includes('?') ? '&' : '?'}${query}`, { signal })
    )
    if (!data) return
    const found: OptionItem[] = (data.items || []).map(props.mapItem)
    const selected = options.value.find(option => option.value === props.modelValue)
    options.value = selected && !found.some(option => option.value === selected.value) ? [selected, ...found] : found
  } catch (error) {
    if (!isAbort(error)) options.value = options.value.filter(option => option.value === props.modelValue)
  }
}

function onSearch(keyword: string) {
  window.clearTimeout(timer)
  timer = window.setTimeout(() => void search(keyword), 250)
}

function update(value: string | number | boolean | unknown[] | null) {
  const next = typeof value === 'string' ? value : ''
  emit('update:modelValue', next)
  emit('change', next)
}

watch(
  () => props.modelValue,
  value => {
    if (value && !options.value.some(option => option.value === value)) {
      options.value = [{ label: value, value }, ...options.value]
      void search(value)
    }
  },
  { immediate: true }
)

onBeforeUnmount(() => {
  window.clearTimeout(timer)
  loader.cancel()
})
</script>

<template>
  <ui-select
    class="remote-filter-select"
    :model-value="modelValue || ''"
    :options="options"
    :loading="loading"
    :placeholder="placeholder"
    filterable
    remote
    clearable
    :allow-create="custom"
    :aria-label="ariaLabel"
    @search="onSearch"
    @focus="options.length <= 1 && search('')"
    @update:model-value="update"
  />
</template>

<style scoped>
.remote-filter-select {
  min-width: 220px;
}
</style>
