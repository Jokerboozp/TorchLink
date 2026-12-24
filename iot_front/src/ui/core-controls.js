import { Comment, Fragment, computed, defineComponent, h, inject, nextTick, provide, ref, watch } from 'vue'
import {
  CheckboxIndicator,
  CheckboxRoot,
  SwitchRoot,
  SwitchThumb,
  TooltipContent,
  TooltipPortal,
  TooltipRoot,
  TooltipTrigger
} from 'reka-ui'
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Eye,
  EyeOff,
  Inbox,
  Info,
  Loader2,
  Minus,
  Plus,
  X,
  XCircle
} from '@lucide/vue'

const kind = value =>
  ({ danger: 'error', error: 'error', primary: 'primary', success: 'success', warning: 'warning', info: 'info' })[value] || 'default'

const FORM_KEY = Symbol('ui-form')
const RADIO_GROUP_KEY = Symbol('ui-radio-group')

export const UiButton = defineComponent({
  name: 'UiButton',
  inheritAttrs: false,
  props: {
    type: String,
    plain: Boolean,
    link: Boolean,
    text: Boolean,
    round: Boolean,
    circle: Boolean,
    size: String,
    loading: Boolean,
    disabled: Boolean,
    nativeType: String
  },
  setup(props, { attrs, slots }) {
    return () => {
      const k = kind(props.type)
      const isText = Boolean(props.link || props.text)
      return h(
        'button',
        {
          ...attrs,
          type: props.nativeType || 'button',
          disabled: props.disabled || props.loading,
          class: [
            'ui-button',
            `ui-button--${k}`,
            `ui-button--${props.size || 'medium'}`,
            props.plain && 'ui-button--plain',
            isText && 'ui-button--text',
            props.round && 'ui-button--round',
            props.circle && 'ui-button--circle',
            props.loading && 'is-loading',
            attrs.class
          ]
        },
        [
          h('span', { class: 'ui-button__content' }, [
            props.loading ? h(Loader2, { class: 'ui-spin', 'aria-hidden': 'true' }) : slots.icon?.(),
            slots.default?.()
          ])
        ]
      )
    }
  }
})

export const UiInput = defineComponent({
  name: 'UiInput',
  inheritAttrs: false,
  props: {
    modelValue: [String, Number],
    type: String,
    rows: Number,
    autosize: [Boolean, Object],
    placeholder: String,
    disabled: Boolean,
    readonly: Boolean,
    clearable: Boolean,
    maxlength: [String, Number],
    showPassword: Boolean,
    resize: String,
    size: String
  },
  emits: ['update:modelValue', 'change', 'input', 'clear'],
  setup(props, { attrs, emit, slots }) {
    const formCtx = inject(FORM_KEY, null)
    const passwordVisible = ref(false)
    const textareaEl = ref(null)

    function resizeTextarea() {
      const el = textareaEl.value
      if (!el || !props.autosize) return
      el.style.height = 'auto'
      const minRows = typeof props.autosize === 'object' ? props.autosize.minRows || 2 : 2
      const maxRows = typeof props.autosize === 'object' ? props.autosize.maxRows || 8 : 8
      const lineHeight = 22
      const minH = minRows * lineHeight + 12
      const maxH = maxRows * lineHeight + 12
      el.style.height = `${Math.min(maxH, Math.max(minH, el.scrollHeight))}px`
    }

    watch(
      () => props.modelValue,
      () => {
        if (props.type === 'textarea' && props.autosize) void nextTick(resizeTextarea)
      }
    )

    return () => {
      const isDisabled = Boolean(props.disabled || formCtx?.disabled?.value)
      const val = props.modelValue == null ? '' : String(props.modelValue)
      const {
        id,
        name,
        autocomplete,
        required,
        'aria-label': ariaLabel,
        onKeydown,
        onKeyup,
        onFocus,
        onBlur,
        class: cls,
        style,
        ...restAttrs
      } = attrs

      const onInput = event => {
        const next = event.target.value
        emit('update:modelValue', next)
        emit('input', next)
        if (next === '') emit('clear')
        if (props.type === 'textarea' && props.autosize) resizeTextarea()
      }
      const onChange = event => emit('change', event.target.value)

      if (props.type === 'textarea') {
        return h(
          'div',
          {
            ...restAttrs,
            style,
            class: ['ui-input', 'ui-input--textarea', isDisabled && 'is-disabled', cls]
          },
          [
            h('textarea', {
              ref: textareaEl,
              id,
              name,
              autocomplete,
              required,
              'aria-label': ariaLabel,
              class: 'ui-input__textarea',
              value: val,
              rows: props.rows || (typeof props.autosize === 'object' ? props.autosize.minRows || 3 : 3),
              placeholder: props.placeholder,
              disabled: isDisabled,
              readonly: props.readonly,
              maxlength: props.maxlength,
              style: props.resize ? { resize: props.resize } : undefined,
              onInput,
              onChange,
              onKeydown,
              onKeyup,
              onFocus,
              onBlur
            })
          ]
        )
      }

      const inputType = props.type === 'password' ? (passwordVisible.value ? 'text' : 'password') : props.type || 'text'
      const showClear = Boolean(props.clearable && val && !isDisabled && !props.readonly)
      const showPwd = Boolean((props.showPassword || props.type === 'password') && props.showPassword)

      return h(
        'div',
        {
          ...restAttrs,
          style,
          class: ['ui-input', `ui-input--${props.size || 'medium'}`, isDisabled && 'is-disabled', cls]
        },
        [
          slots.prefix ? h('span', { class: 'ui-input__prefix' }, slots.prefix()) : null,
          h('input', {
            id,
            name,
            autocomplete,
            required,
            'aria-label': ariaLabel,
            class: 'ui-input__el',
            type: inputType,
            value: val,
            placeholder: props.placeholder,
            disabled: isDisabled,
            readonly: props.readonly,
            maxlength: props.maxlength,
            onInput,
            onChange,
            onKeydown,
            onKeyup,
            onFocus,
            onBlur
          }),
          showClear
            ? h(
                'button',
                {
                  type: 'button',
                  class: 'ui-input__action',
                  'aria-label': '清空',
                  tabindex: -1,
                  onClick: () => {
                    emit('update:modelValue', '')
                    emit('input', '')
                    emit('change', '')
                    emit('clear')
                  }
                },
                [h(X)]
              )
            : null,
          showPwd
            ? h(
                'button',
                {
                  type: 'button',
                  class: 'ui-input__action',
                  'aria-label': passwordVisible.value ? '隐藏密码' : '显示密码',
                  tabindex: -1,
                  onClick: () => {
                    passwordVisible.value = !passwordVisible.value
                  }
                },
                [h(passwordVisible.value ? EyeOff : Eye)]
              )
            : null,
          slots.suffix ? h('span', { class: 'ui-input__suffix' }, slots.suffix()) : null
        ]
      )
    }
  }
})

export const UiInputNumber = defineComponent({
  name: 'UiInputNumber',
  inheritAttrs: false,
  props: {
    modelValue: Number,
    min: Number,
    max: Number,
    step: { type: Number, default: 1 },
    precision: Number,
    disabled: Boolean,
    placeholder: String
  },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, emit }) {
    const formCtx = inject(FORM_KEY, null)
    const clamp = value => {
      if (value == null || Number.isNaN(value)) return null
      let next = value
      if (props.min != null && next < props.min) next = props.min
      if (props.max != null && next > props.max) next = props.max
      if (props.precision != null) next = Number(next.toFixed(props.precision))
      return next
    }
    const commit = next => {
      const clamped = clamp(next)
      emit('update:modelValue', clamped)
      emit('change', clamped)
    }
    return () => {
      const isDisabled = Boolean(props.disabled || formCtx?.disabled?.value)
      const { id, name, required, 'aria-label': ariaLabel, class: cls, style, ...restAttrs } = attrs
      const current = props.modelValue
      const stepBy = delta => {
        if (isDisabled) return
        const base = typeof current === 'number' && !Number.isNaN(current) ? current : props.min != null ? props.min : 0
        commit(base + delta)
      }
      return h('div', { ...restAttrs, style, class: ['ui-input-number', isDisabled && 'is-disabled', cls] }, [
        h(
          'button',
          {
            type: 'button',
            class: 'ui-input-number__btn',
            disabled: isDisabled || (props.min != null && current != null && current <= props.min),
            'aria-label': '减少',
            tabindex: -1,
            onClick: () => stepBy(-(props.step || 1))
          },
          [h(Minus)]
        ),
        h('input', {
          id,
          name,
          required,
          'aria-label': ariaLabel,
          class: 'ui-input-number__el',
          type: 'number',
          value: current ?? '',
          min: props.min,
          max: props.max,
          step: props.step || 'any',
          disabled: isDisabled,
          placeholder: props.placeholder,
          onInput: event => {
            const raw = event.target.value
            if (raw === '' || raw === '-') {
              emit('update:modelValue', null)
              return
            }
            const parsed = Number(raw)
            if (!Number.isNaN(parsed)) {
              emit('update:modelValue', parsed)
              emit('change', parsed)
            }
          },
          onBlur: event => {
            const raw = event.target.value
            if (raw === '') {
              commit(null)
              return
            }
            const parsed = Number(raw)
            if (!Number.isNaN(parsed)) commit(parsed)
          }
        }),
        h(
          'button',
          {
            type: 'button',
            class: 'ui-input-number__btn',
            disabled: isDisabled || (props.max != null && current != null && current >= props.max),
            'aria-label': '增加',
            tabindex: -1,
            onClick: () => stepBy(props.step || 1)
          },
          [h(Plus)]
        )
      ])
    }
  }
})

export const UiCard = defineComponent({
  name: 'UiCard',
  inheritAttrs: false,
  props: { shadow: String, header: String },
  setup(props, { attrs, slots }) {
    return () =>
      h('section', { ...attrs, class: ['ui-card', attrs.class] }, [
        slots.header || props.header
          ? h('header', { class: 'ui-card__header' }, [
              slots.header ? slots.header() : h('div', { class: 'ui-card__title' }, props.header)
            ])
          : null,
        h('div', { class: 'ui-card__content' }, slots.default?.()),
        slots.footer ? h('footer', { class: 'ui-card__footer' }, slots.footer()) : null
      ])
  }
})

export const UiTag = defineComponent({
  name: 'UiTag',
  inheritAttrs: false,
  props: { type: String, round: Boolean, effect: String, size: String },
  setup(props, { attrs, slots }) {
    return () =>
      h(
        'span',
        {
          ...attrs,
          class: [
            'ui-tag',
            `ui-tag--${kind(props.type)}`,
            `ui-tag--${props.size || 'small'}`,
            props.round && 'ui-tag--round',
            props.effect === 'plain' && 'ui-tag--plain',
            attrs.class
          ]
        },
        slots.default?.()
      )
  }
})

const alertIcons = {
  info: Info,
  success: CheckCircle2,
  warning: AlertTriangle,
  error: XCircle
}

export const UiAlert = defineComponent({
  name: 'UiAlert',
  inheritAttrs: false,
  props: { title: String, description: String, type: String, closable: { type: Boolean, default: true }, showIcon: Boolean },
  emits: ['close'],
  setup(props, { attrs, slots, emit }) {
    const visible = ref(true)
    return () => {
      if (!visible.value) return null
      const k = kind(props.type) === 'default' ? 'info' : kind(props.type)
      const Icon = alertIcons[k] || Info
      const body = slots.default?.() || props.description
      return h('div', { ...attrs, role: 'alert', class: ['ui-alert', `ui-alert--${k}`, attrs.class] }, [
        h(Icon, { class: 'ui-alert__icon', 'aria-hidden': 'true' }),
        h('div', { class: 'ui-alert__body' }, [
          slots.title || props.title ? h('div', { class: 'ui-alert__title' }, slots.title ? slots.title() : props.title) : null,
          body ? h('div', { class: 'ui-alert__desc' }, body) : null
        ]),
        props.closable
          ? h(
              'button',
              {
                type: 'button',
                class: 'ui-alert__close',
                'aria-label': '关闭提示',
                onClick: () => {
                  visible.value = false
                  emit('close')
                }
              },
              [h(X)]
            )
          : null
      ])
    }
  }
})

export const UiEmpty = defineComponent({
  name: 'UiEmpty',
  inheritAttrs: false,
  props: { description: String, imageSize: [Number, String] },
  setup(props, { attrs, slots }) {
    return () =>
      h('div', { ...attrs, class: ['ui-empty', attrs.class] }, [
        h(Inbox, { class: 'ui-empty__icon', 'aria-hidden': 'true' }),
        h('p', { class: 'ui-empty__text' }, props.description || '暂无数据'),
        slots.default ? h('div', { class: 'ui-empty__extra' }, slots.default()) : null
      ])
  }
})

export const UiForm = defineComponent({
  name: 'UiForm',
  inheritAttrs: false,
  props: { model: Object, labelPosition: String, inline: Boolean, disabled: Boolean },
  setup(props, { attrs, slots }) {
    provide(FORM_KEY, {
      labelPosition: computed(() => props.labelPosition || 'left'),
      disabled: computed(() => Boolean(props.disabled))
    })
    return () =>
      h(
        'form',
        {
          ...attrs,
          class: ['ui-form', props.inline && 'ui-form-inline', props.labelPosition === 'top' && 'ui-form--top', attrs.class],
          onSubmit: event => {
            if (!attrs.onSubmit) event.preventDefault()
            else attrs.onSubmit(event)
          }
        },
        slots.default?.()
      )
  }
})

export const UiFormItem = defineComponent({
  name: 'UiFormItem',
  inheritAttrs: false,
  props: { label: String, prop: String, required: Boolean, error: String },
  setup(props, { attrs, slots }) {
    const formCtx = inject(FORM_KEY, null)
    return () => {
      const top = formCtx?.labelPosition?.value === 'top'
      return h(
        'div',
        {
          ...attrs,
          class: ['ui-form-item', top && 'ui-form-item--top', props.error && 'is-error', attrs.class]
        },
        [
          props.label
            ? h('label', { class: 'ui-form-item__label' }, [
                props.required ? h('span', { class: 'ui-form-item__req', 'aria-hidden': 'true' }, '*') : null,
                props.label
              ])
            : null,
          h('div', { class: 'ui-form-item__control' }, [
            slots.default?.(),
            props.error ? h('p', { class: 'ui-form-item__error', role: 'alert' }, props.error) : null
          ])
        ]
      )
    }
  }
})

export const UiDescriptionsItem = defineComponent({
  name: 'UiDescriptionsItem',
  inheritAttrs: false,
  props: { label: String, span: Number },
  setup(_, { slots }) {
    return () => slots.default?.()
  }
})

export const UiDescriptions = defineComponent({
  name: 'UiDescriptions',
  inheritAttrs: false,
  props: { column: [Number, Object], border: Boolean, size: String },
  setup(props, { attrs, slots }) {
    return () => {
      const items = []
      const visit = nodes => {
        for (const node of nodes || []) {
          if (!node || node.type === Comment) continue
          if (Array.isArray(node)) {
            visit(node)
            continue
          }
          if (node.type === Fragment) {
            visit(node.children)
            continue
          }
          if (node.type === UiDescriptionsItem || node.type?.name === 'UiDescriptionsItem') {
            items.push({
              label: node.props?.label || '',
              span: Number(node.props?.span) || 1,
              content: node.children?.default?.()
            })
          }
        }
      }
      visit(slots.default?.())
      const cols = typeof props.column === 'number' ? Math.max(1, props.column) : 1
      return h(
        'div',
        {
          ...attrs,
          class: ['ui-descriptions', props.border && 'ui-descriptions--bordered', `ui-descriptions--${props.size || 'small'}`, attrs.class],
          style: { '--desc-cols': cols, ...(attrs.style || {}) }
        },
        items.map((item, idx) =>
          h(
            'div',
            {
              key: idx,
              class: 'ui-descriptions__cell',
              style: item.span > 1 ? { gridColumn: `span ${Math.min(item.span, cols)}` } : undefined
            },
            [
              h('div', { class: 'ui-descriptions__label' }, item.label),
              h('div', { class: 'ui-descriptions__value' }, item.content)
            ]
          )
        )
      )
    }
  }
})

export const UiRadioGroup = defineComponent({
  name: 'UiRadioGroup',
  inheritAttrs: false,
  props: { modelValue: [String, Number, Boolean], size: String, disabled: Boolean },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, slots, emit }) {
    const hasButtons = ref(false)
    provide(RADIO_GROUP_KEY, {
      modelValue: computed(() => props.modelValue),
      disabled: computed(() => Boolean(props.disabled)),
      size: computed(() => props.size || 'medium'),
      markButtons: () => {
        hasButtons.value = true
      },
      select: value => {
        if (props.disabled) return
        emit('update:modelValue', value)
        emit('change', value)
      }
    })
    return () =>
      h(
        'div',
        {
          ...attrs,
          role: 'radiogroup',
          class: [
            'ui-radio-group',
            hasButtons.value && 'ui-radio-group--buttons',
            `ui-radio-group--${props.size || 'medium'}`,
            attrs.class
          ]
        },
        slots.default?.()
      )
  }
})

export const UiRadioButton = defineComponent({
  name: 'UiRadioButton',
  inheritAttrs: false,
  props: { value: [String, Number, Boolean], label: String, disabled: Boolean },
  setup(props, { attrs, slots }) {
    const group = inject(RADIO_GROUP_KEY, null)
    group?.markButtons()
    return () => {
      const val = props.value ?? props.label
      const checked = group?.modelValue?.value === val
      const isDisabled = Boolean(props.disabled || group?.disabled?.value)
      return h(
        'button',
        {
          ...attrs,
          type: 'button',
          role: 'radio',
          'aria-checked': checked ? 'true' : 'false',
          disabled: isDisabled,
          class: ['ui-radio-button', checked && 'is-checked', attrs.class],
          onClick: () => {
            if (!isDisabled) group?.select(val)
          }
        },
        [h('span', { class: 'ui-radio-button__label' }, slots.default?.() || props.label)]
      )
    }
  }
})

export const UiRadio = defineComponent({
  name: 'UiRadio',
  inheritAttrs: false,
  props: { value: [String, Number, Boolean], label: String, disabled: Boolean },
  setup(props, { attrs, slots }) {
    const group = inject(RADIO_GROUP_KEY, null)
    return () => {
      const val = props.value ?? props.label
      const checked = group?.modelValue?.value === val
      const isDisabled = Boolean(props.disabled || group?.disabled?.value)
      return h(
        'label',
        {
          ...attrs,
          class: ['ui-radio', checked && 'is-checked', isDisabled && 'is-disabled', attrs.class],
          onClick: event => {
            event.preventDefault()
            if (!isDisabled) group?.select(val)
          }
        },
        [
          h('span', { class: 'ui-radio__dot', role: 'radio', 'aria-checked': checked ? 'true' : 'false', tabindex: isDisabled ? -1 : 0 }),
          h('span', { class: 'ui-radio__label' }, slots.default?.() || props.label)
        ]
      )
    }
  }
})

export const UiCheckbox = defineComponent({
  name: 'UiCheckbox',
  inheritAttrs: false,
  props: { modelValue: Boolean, indeterminate: Boolean, disabled: Boolean, label: String },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, slots, emit }) {
    return () => {
      const state = props.indeterminate ? 'indeterminate' : Boolean(props.modelValue)
      const labelContent = slots.default?.() || props.label
      return h('label', { class: ['ui-checkbox', props.disabled && 'is-disabled', attrs.class], style: attrs.style }, [
        h(
          CheckboxRoot,
          {
            class: 'ui-checkbox__box',
            modelValue: state,
            disabled: props.disabled,
            'aria-label': attrs['aria-label'] || props.label,
            'onUpdate:modelValue': val => {
              const next = val === true
              emit('update:modelValue', next)
              emit('change', next)
            }
          },
          {
            default: () =>
              h(CheckboxIndicator, { class: 'ui-checkbox__indicator' }, { default: () => h(props.indeterminate ? Minus : Check) })
          }
        ),
        labelContent ? h('span', { class: 'ui-checkbox__label' }, labelContent) : null
      ])
    }
  }
})

export const UiSwitch = defineComponent({
  name: 'UiSwitch',
  inheritAttrs: false,
  props: {
    modelValue: [Boolean, String, Number],
    disabled: Boolean,
    loading: Boolean,
    activeText: String,
    inactiveText: String,
    activeValue: { type: [Boolean, String, Number], default: true },
    inactiveValue: { type: [Boolean, String, Number], default: false }
  },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, emit }) {
    return () => {
      const checked = props.modelValue === props.activeValue
      const isDisabled = Boolean(props.disabled || props.loading)
      return h('span', { class: ['ui-switch-field', attrs.class], style: attrs.style }, [
        h(
          SwitchRoot,
          {
            class: 'ui-switch',
            modelValue: checked,
            disabled: isDisabled,
            'aria-label': attrs['aria-label'] || props.activeText || '开关',
            'onUpdate:modelValue': val => {
              const next = val ? props.activeValue : props.inactiveValue
              emit('update:modelValue', next)
              emit('change', next)
            }
          },
          { default: () => h(SwitchThumb, { class: 'ui-switch__thumb' }) }
        ),
        props.activeText || props.inactiveText
          ? h(
              'span',
              { class: 'ui-switch-label' },
              checked || props.inactiveText === undefined ? props.activeText : props.inactiveText
            )
          : null
      ])
    }
  }
})

export const UiProgress = defineComponent({
  name: 'UiProgress',
  inheritAttrs: false,
  props: { percentage: Number, status: String, strokeWidth: Number, showText: { type: Boolean, default: true } },
  setup(props, { attrs }) {
    return () => {
      const pct = Math.max(0, Math.min(100, Number(props.percentage || 0)))
      const st = props.status === 'exception' ? 'error' : props.status || 'default'
      return h('div', { ...attrs, class: ['ui-progress', `ui-progress--${st}`, attrs.class] }, [
        h('div', { class: 'ui-progress__track', style: { height: `${props.strokeWidth || 8}px` } }, [
          h('div', { class: 'ui-progress__fill', style: { width: `${pct}%` } })
        ]),
        props.showText ? h('span', { class: 'ui-progress__text' }, `${Math.round(pct)}%`) : null
      ])
    }
  }
})

export const UiSkeleton = defineComponent({
  name: 'UiSkeleton',
  inheritAttrs: false,
  props: { rows: { type: Number, default: 1 }, animated: Boolean, loading: { type: Boolean, default: true } },
  setup(props, { attrs, slots }) {
    return () =>
      props.loading
        ? h(
            'div',
            { ...attrs, class: ['ui-skeleton', props.animated && 'is-animated', attrs.class] },
            Array.from({ length: props.rows }, (_, index) =>
              h('div', { key: index, class: ['ui-skeleton__line', index === props.rows - 1 && props.rows > 1 && 'is-short'] })
            )
          )
        : slots.default?.()
  }
})

export const UiTooltip = defineComponent({
  name: 'UiTooltip',
  inheritAttrs: false,
  props: { content: String, placement: String },
  setup(props, { slots }) {
    return () => {
      const side = String(props.placement || 'top').split('-')[0]
      return h(TooltipRoot, null, {
        default: () => [
          h(TooltipTrigger, { asChild: true }, { default: () => slots.default?.() }),
          h(TooltipPortal, null, {
            default: () =>
              h(
                TooltipContent,
                { side, sideOffset: 6, class: 'ui-tooltip' },
                { default: () => slots.content?.() || props.content }
              )
          })
        ]
      })
    }
  }
})
