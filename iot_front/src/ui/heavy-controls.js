import { defineComponent, h, ref } from 'vue'
import { X } from '@lucide/vue'

function toLocalDateTimeInput(ms) {
  if (!ms || Number.isNaN(Number(ms))) return ''
  const d = new Date(Number(ms))
  const pad = n => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function fromLocalDateTimeInput(value) {
  if (!value) return null
  const ms = Date.parse(value)
  return Number.isNaN(ms) ? null : ms
}

export const UiTimePicker = defineComponent({
  name: 'UiTimePicker',
  inheritAttrs: false,
  props: { modelValue: String, valueFormat: String, format: String, placeholder: String, clearable: Boolean, disabled: Boolean },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, emit }) {
    return () =>
      h('div', { ...attrs, class: ['ui-time-picker', 'ui-picker-box', props.disabled && 'is-disabled', attrs.class] }, [
        h('input', {
          type: 'time',
          class: 'ui-picker-box__el',
          value: props.modelValue || '',
          disabled: props.disabled,
          placeholder: props.placeholder,
          'aria-label': attrs['aria-label'] || props.placeholder || '选择时间',
          onInput: event => {
            const val = event.target.value || ''
            emit('update:modelValue', val)
            emit('change', val)
          }
        }),
        props.clearable && props.modelValue && !props.disabled
          ? h(
              'button',
              {
                type: 'button',
                class: 'ui-input__action',
                'aria-label': '清空时间',
                onClick: () => {
                  emit('update:modelValue', '')
                  emit('change', '')
                }
              },
              [h(X)]
            )
          : null
      ])
  }
})

export const UiDateRange = defineComponent({
  name: 'UiDateRange',
  inheritAttrs: false,
  props: { modelValue: Array, clearable: Boolean, disabled: Boolean, disableFuture: Boolean },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, emit }) {
    return () => {
      const start = Array.isArray(props.modelValue) ? props.modelValue[0] : null
      const end = Array.isArray(props.modelValue) ? props.modelValue[1] : null
      const maxStr = props.disableFuture ? toLocalDateTimeInput(Date.now()) : undefined
      const update = (nextStart, nextEnd) => {
        if (nextStart == null && nextEnd == null) {
          emit('update:modelValue', null)
          emit('change', null)
          return
        }
        const pair = [nextStart ?? nextEnd, nextEnd ?? nextStart]
        emit('update:modelValue', pair)
        emit('change', pair)
      }
      return h('div', { ...attrs, class: ['ui-date-range', 'ui-picker-box', props.disabled && 'is-disabled', attrs.class] }, [
        h('input', {
          type: 'datetime-local',
          class: 'ui-picker-box__el',
          value: toLocalDateTimeInput(start),
          max: maxStr,
          disabled: props.disabled,
          'aria-label': '开始时间',
          onChange: event => update(fromLocalDateTimeInput(event.target.value), end)
        }),
        h('span', { class: 'ui-date-range__sep', 'aria-hidden': 'true' }, '→'),
        h('input', {
          type: 'datetime-local',
          class: 'ui-picker-box__el',
          value: toLocalDateTimeInput(end),
          max: maxStr,
          disabled: props.disabled,
          'aria-label': '结束时间',
          onChange: event => update(start, fromLocalDateTimeInput(event.target.value))
        }),
        props.clearable && (start != null || end != null) && !props.disabled
          ? h(
              'button',
              {
                type: 'button',
                class: 'ui-input__action',
                'aria-label': '清空时间范围',
                onClick: () => update(null, null)
              },
              [h(X)]
            )
          : null
      ])
    }
  }
})

export const UiDateTime = defineComponent({
  name: 'UiDateTime',
  inheritAttrs: false,
  props: { modelValue: Number, clearable: Boolean, disabled: Boolean, disablePast: Boolean, disableFuture: Boolean, placeholder: String },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, emit }) {
    return () =>
      h('div', { ...attrs, class: ['ui-date-time', 'ui-picker-box', props.disabled && 'is-disabled', attrs.class] }, [
        h('input', {
          type: 'datetime-local',
          class: 'ui-picker-box__el',
          value: toLocalDateTimeInput(props.modelValue),
          min: props.disablePast ? toLocalDateTimeInput(Date.now() - 60000) : undefined,
          max: props.disableFuture ? toLocalDateTimeInput(Date.now()) : undefined,
          disabled: props.disabled,
          'aria-label': attrs['aria-label'] || props.placeholder || '选择日期时间',
          onChange: event => {
            const ms = fromLocalDateTimeInput(event.target.value)
            emit('update:modelValue', ms)
            emit('change', ms)
          }
        }),
        props.clearable && props.modelValue != null && !props.disabled
          ? h(
              'button',
              {
                type: 'button',
                class: 'ui-input__action',
                'aria-label': '清空日期时间',
                onClick: () => {
                  emit('update:modelValue', null)
                  emit('change', null)
                }
              },
              [h(X)]
            )
          : null
      ])
  }
})

export const UiMonth = defineComponent({
  name: 'UiMonth',
  inheritAttrs: false,
  props: { modelValue: String, clearable: Boolean, disabled: Boolean, placeholder: String },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, emit }) {
    return () =>
      h('div', { ...attrs, class: ['ui-month', 'ui-picker-box', props.disabled && 'is-disabled', attrs.class] }, [
        h('input', {
          type: 'month',
          class: 'ui-picker-box__el',
          value: props.modelValue || '',
          disabled: props.disabled,
          'aria-label': attrs['aria-label'] || props.placeholder || '选择月份',
          onChange: event => {
            const val = event.target.value || ''
            emit('update:modelValue', val)
            emit('change', val)
          }
        }),
        props.clearable && props.modelValue && !props.disabled
          ? h(
              'button',
              {
                type: 'button',
                class: 'ui-input__action',
                'aria-label': '清空月份',
                onClick: () => {
                  emit('update:modelValue', '')
                  emit('change', '')
                }
              },
              [h(X)]
            )
          : null
      ])
  }
})

export const UiUpload = defineComponent({
  name: 'UiUpload',
  inheritAttrs: false,
  props: {
    drag: Boolean,
    autoUpload: Boolean,
    disabled: Boolean,
    limit: Number,
    accept: String,
    onChange: Function,
    onRemove: Function,
    onExceed: Function
  },
  setup(props, { attrs, slots, expose }) {
    const inputEl = ref(null)
    const files = ref([])
    const dragging = ref(false)

    function clearFiles() {
      files.value = []
      if (inputEl.value) inputEl.value.value = ''
    }
    expose({ clearFiles })

    function handleFiles(fileList) {
      if (props.disabled || !fileList?.length) return
      const incoming = Array.from(fileList)
      if (props.limit && incoming.length > props.limit) {
        props.onExceed?.(incoming, files.value)
        return
      }
      const next = props.limit === 1 ? incoming.slice(0, 1) : [...files.value, ...incoming]
      files.value = next
      for (const file of incoming.slice(0, props.limit || incoming.length)) {
        props.onChange?.({ raw: file, size: file.size, name: file.name })
      }
      if (inputEl.value) inputEl.value.value = ''
    }

    function removeFile(index) {
      const [removed] = files.value.splice(index, 1)
      if (removed) props.onRemove?.({ raw: removed, size: removed.size, name: removed.name })
    }

    return () =>
      h('div', { ...attrs, class: ['ui-upload', attrs.class] }, [
        h('input', {
          ref: inputEl,
          type: 'file',
          class: 'ui-upload__native',
          accept: props.accept,
          multiple: !props.limit || props.limit > 1,
          disabled: props.disabled,
          onChange: event => handleFiles(event.target.files)
        }),
        h(
          'div',
          {
            class: ['ui-upload__trigger', props.drag && 'ui-upload__dragger', dragging.value && 'is-dragging', props.disabled && 'is-disabled'],
            role: 'button',
            tabindex: props.disabled ? -1 : 0,
            onClick: () => {
              if (!props.disabled) inputEl.value?.click()
            },
            onKeydown: event => {
              if (!props.disabled && (event.key === 'Enter' || event.key === ' ')) {
                event.preventDefault()
                inputEl.value?.click()
              }
            },
            onDragover: event => {
              if (!props.drag || props.disabled) return
              event.preventDefault()
              dragging.value = true
            },
            onDragleave: () => {
              dragging.value = false
            },
            onDrop: event => {
              if (!props.drag || props.disabled) return
              event.preventDefault()
              dragging.value = false
              handleFiles(event.dataTransfer?.files)
            }
          },
          slots.default?.()
        ),
        files.value.length
          ? h(
              'ul',
              { class: 'ui-upload__list' },
              files.value.map((f, idx) =>
                h('li', { key: `${f.name}-${idx}`, class: 'ui-upload__item' }, [
                  h('span', f.name),
                  h(
                    'button',
                    { type: 'button', class: 'ui-input__action', 'aria-label': `移除 ${f.name}`, onClick: () => removeFile(idx) },
                    [h(X)]
                  )
                ])
              )
            )
          : null,
        slots.tip?.()
      ])
  }
})
