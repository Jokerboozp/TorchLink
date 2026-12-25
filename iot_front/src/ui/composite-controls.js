import { Comment, Fragment, computed, defineAsyncComponent, defineComponent, h, nextTick, ref, watch } from 'vue'
import {
  AccordionContent,
  AccordionHeader,
  AccordionItem,
  AccordionRoot,
  AccordionTrigger,
  DialogClose,
  DialogContent,
  DialogOverlay,
  DialogPortal,
  DialogRoot,
  DialogTitle,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuPortal,
  DropdownMenuRoot,
  DropdownMenuTrigger,
  PopoverAnchor,
  PopoverContent,
  PopoverPortal,
  PopoverRoot,
  TabsContent,
  TabsList,
  TabsRoot,
  TabsTrigger,
  TooltipProvider
} from 'reka-ui'
import { Check, ChevronDown, ChevronLeft, ChevronRight, Loader2, Search, X } from '@lucide/vue'
import { UiFeedbackHost } from './feedback.js'

function nested(nodes, result = []) {
  for (const node of nodes || []) {
    if (!node || node.type === Comment) continue
    if (Array.isArray(node)) {
      nested(node, result)
      continue
    }
    if (node.type === Fragment) {
      nested(node.children, result)
      continue
    }
    result.push(node)
  }
  return result
}

export const UiOption = defineComponent({
  name: 'UiOption',
  props: { label: String, value: [String, Number, Boolean], disabled: Boolean },
  setup() {
    return () => null
  }
})

export const UiSelect = defineComponent({
  name: 'UiSelect',
  inheritAttrs: false,
  props: {
    modelValue: [String, Number, Boolean, Array],
    options: Array,
    multiple: Boolean,
    filterable: Boolean,
    remote: Boolean,
    loading: Boolean,
    clearable: Boolean,
    disabled: Boolean,
    placeholder: String,
    collapseTags: Boolean,
    collapseTagsTooltip: Boolean,
    allowCreate: Boolean
  },
  emits: ['update:modelValue', 'change', 'search', 'focus'],
  setup(props, { attrs, slots, emit }) {
    const open = ref(false)
    const query = ref('')
    const searchInput = ref(null)

    watch(open, value => {
      if (value) {
        query.value = ''
        emit('focus')
        if (props.filterable || props.allowCreate || props.remote) {
          void nextTick(() => searchInput.value?.focus())
        }
      }
    })

    return () => {
      const slotOptions = nested(slots.default?.())
        .filter(node => node.type === UiOption || node.type?.name === 'UiOption')
        .map(node => ({
          label: node.props?.label ?? String(node.props?.value ?? ''),
          value: node.props?.value,
          disabled: Boolean(node.props?.disabled)
        }))
      const allOptions = Array.isArray(props.options) ? props.options : slotOptions
      const selectedArray = props.multiple ? (Array.isArray(props.modelValue) ? props.modelValue : []) : []
      const hasValue = props.multiple
        ? selectedArray.length > 0
        : props.modelValue !== '' && props.modelValue !== null && props.modelValue !== undefined

      const labelOf = value => {
        const hit = allOptions.find(opt => opt.value === value)
        return hit ? hit.label : String(value)
      }

      const keyword = query.value.trim().toLowerCase()
      const filteredOptions =
        props.remote || !keyword
          ? allOptions
          : allOptions.filter(opt => String(opt.label).toLowerCase().includes(keyword) || String(opt.value).toLowerCase().includes(keyword))

      const trimmedQuery = query.value.trim()
      const canCreate =
        props.allowCreate &&
        trimmedQuery !== '' &&
        !allOptions.some(opt => String(opt.value) === trimmedQuery || String(opt.label) === trimmedQuery)

      const selectValue = value => {
        if (props.multiple) {
          const exists = selectedArray.includes(value)
          const next = exists ? selectedArray.filter(v => v !== value) : [...selectedArray, value]
          emit('update:modelValue', next)
          emit('change', next)
        } else {
          emit('update:modelValue', value)
          emit('change', value)
          open.value = false
        }
      }

      const removeTag = (value, event) => {
        event.stopPropagation()
        if (props.disabled) return
        const next = selectedArray.filter(v => v !== value)
        emit('update:modelValue', next)
        emit('change', next)
      }

      const clearAll = event => {
        event.stopPropagation()
        if (props.disabled) return
        const next = props.multiple ? [] : ''
        emit('update:modelValue', next)
        emit('change', next)
      }

      const { 'aria-label': ariaLabel, class: cls, style, ...restAttrs } = attrs

      const renderValue = () => {
        if (!hasValue) return h('span', { class: 'ui-select__placeholder' }, props.placeholder || '请选择')
        if (!props.multiple) return h('span', { class: 'ui-select__value' }, labelOf(props.modelValue))
        const visibleTags = props.collapseTags ? selectedArray.slice(0, 2) : selectedArray
        const hiddenCount = selectedArray.length - visibleTags.length
        return h('span', { class: 'ui-select__tags' }, [
          ...visibleTags.map(v =>
            h('span', { key: String(v), class: 'ui-select__tag' }, [
              h('span', labelOf(v)),
              !props.disabled
                ? h(
                    'button',
                    { type: 'button', class: 'ui-select__tag-remove', 'aria-label': `移除 ${labelOf(v)}`, onClick: e => removeTag(v, e) },
                    [h(X)]
                  )
                : null
            ])
          ),
          hiddenCount > 0 ? h('span', { class: 'ui-select__tag ui-select__tag--more' }, `+${hiddenCount}`) : null
        ])
      }

      return h(
        PopoverRoot,
        {
          open: open.value,
          'onUpdate:open': next => {
            if (!props.disabled) open.value = next
          }
        },
        {
          default: () => [
            h(
              PopoverAnchor,
              { asChild: true },
              {
                default: () =>
                  h(
                    'button',
                    {
                      ...restAttrs,
                      style,
                      type: 'button',
                      role: 'combobox',
                      'aria-expanded': open.value ? 'true' : 'false',
                      'aria-label': ariaLabel || props.placeholder,
                      disabled: props.disabled,
                      class: ['ui-select', open.value && 'is-open', props.disabled && 'is-disabled', cls],
                      onClick: () => {
                        if (!props.disabled) open.value = !open.value
                      }
                    },
                    [
                      renderValue(),
                      h('span', { class: 'ui-select__icons' }, [
                        props.clearable && hasValue && !props.disabled
                          ? h('span', { class: 'ui-select__clear', role: 'button', 'aria-label': '清空', onClick: clearAll }, [h(X)])
                          : null,
                        h(ChevronDown, { class: 'ui-select__chevron', 'aria-hidden': 'true' })
                      ])
                    ]
                  )
              }
            ),
            h(PopoverPortal, null, {
              default: () =>
                h(
                  PopoverContent,
                  {
                    class: 'ui-select-popover',
                    side: 'bottom',
                    align: 'start',
                    sideOffset: 4,
                    avoidCollisions: true
                  },
                  {
                    default: () => [
                      props.filterable || props.allowCreate || props.remote
                        ? h('div', { class: 'ui-select-popover__search' }, [
                            h(Search, { class: 'ui-select-popover__search-icon', 'aria-hidden': 'true' }),
                            h('input', {
                              ref: searchInput,
                              type: 'search',
                              class: 'ui-select-popover__search-input',
                              value: query.value,
                              placeholder: props.allowCreate ? '搜索或回车输入自定义值' : '搜索选项',
                              onInput: event => {
                                query.value = event.target.value
                                if (props.remote) emit('search', query.value)
                              },
                              onKeydown: event => {
                                if (event.key === 'Enter' && canCreate) {
                                  event.preventDefault()
                                  selectValue(trimmedQuery)
                                  query.value = ''
                                }
                              }
                            })
                          ])
                        : null,
                      h('div', { class: 'ui-select-popover__list', role: 'listbox' }, [
                        props.loading
                          ? h('div', { class: 'ui-select-popover__empty' }, [h(Loader2, { class: 'ui-spin' }), '加载中…'])
                          : null,
                        canCreate
                          ? h(
                              'button',
                              {
                                type: 'button',
                                class: 'ui-select-option is-create',
                                onClick: () => {
                                  selectValue(trimmedQuery)
                                  query.value = ''
                                }
                              },
                              `使用「${trimmedQuery}」`
                            )
                          : null,
                        ...filteredOptions.map(opt => {
                          const selected = props.multiple ? selectedArray.includes(opt.value) : props.modelValue === opt.value
                          return h(
                            'button',
                            {
                              key: String(opt.value),
                              type: 'button',
                              role: 'option',
                              'aria-selected': selected ? 'true' : 'false',
                              disabled: opt.disabled,
                              class: ['ui-select-option', selected && 'is-selected', opt.disabled && 'is-disabled'],
                              onClick: () => {
                                if (!opt.disabled) selectValue(opt.value)
                              }
                            },
                            [h('span', { class: 'ui-select-option__label' }, opt.label), selected ? h(Check, { class: 'ui-select-option__check' }) : null]
                          )
                        }),
                        !props.loading && !filteredOptions.length && !canCreate
                          ? h('div', { class: 'ui-select-popover__empty' }, '无匹配选项')
                          : null
                      ])
                    ]
                  }
                )
            })
          ]
        }
      )
    }
  }
})

export const UiDialog = defineComponent({
  name: 'UiDialog',
  inheritAttrs: false,
  props: {
    modelValue: Boolean,
    title: String,
    width: [String, Number],
    closeOnClickModal: { type: Boolean, default: false },
    closeOnPressEscape: { type: Boolean, default: true },
    showClose: { type: Boolean, default: true },
    destroyOnClose: Boolean,
    top: String
  },
  emits: ['update:modelValue', 'close', 'closed'],
  setup(props, { attrs, slots, emit }) {
    const everOpened = ref(props.modelValue)
    watch(
      () => props.modelValue,
      (open, prev) => {
        if (open) everOpened.value = true
        if (prev && !open) emit('closed')
      }
    )
    return () => {
      const shouldMount = props.modelValue || (!props.destroyOnClose && everOpened.value)
      const widthVal = typeof props.width === 'number' ? `${props.width}px` : props.width || 'min(680px, 94vw)'
      return h(
        DialogRoot,
        {
          open: props.modelValue,
          'onUpdate:open': value => {
            emit('update:modelValue', value)
            if (!value) emit('close')
          }
        },
        {
          default: () =>
            shouldMount
              ? h(DialogPortal, null, {
                  default: () => [
                    props.modelValue ? h(DialogOverlay, { class: 'ui-overlay' }) : null,
                    h(
                      DialogContent,
                      {
                        ...attrs,
                        forceMount: !props.destroyOnClose,
                        class: ['ui-dialog', !props.modelValue && 'is-hidden', attrs.class],
                        style: { width: widthVal, maxWidth: '94vw', ...(attrs.style || {}) },
                        onPointerDownOutside: event => {
                          if (!props.closeOnClickModal) event.preventDefault()
                        },
                        onInteractOutside: event => {
                          if (!props.closeOnClickModal) event.preventDefault()
                        },
                        onEscapeKeyDown: event => {
                          if (!props.closeOnPressEscape) event.preventDefault()
                        }
                      },
                      {
                        default: () => [
                          h('header', { class: 'ui-dialog__header' }, [
                            slots.header
                              ? slots.header()
                              : h(DialogTitle, { class: 'ui-dialog__title' }, { default: () => props.title || '' }),
                            props.showClose
                              ? h(
                                  DialogClose,
                                  { class: 'ui-dialog__close', 'aria-label': '关闭弹窗' },
                                  { default: () => h(X) }
                                )
                              : null
                          ]),
                          h('div', { class: 'ui-dialog__body' }, slots.default?.()),
                          slots.footer ? h('footer', { class: 'ui-dialog__footer' }, slots.footer()) : null
                        ]
                      }
                    )
                  ]
                })
              : null
        }
      )
    }
  }
})

export const UiDrawer = defineComponent({
  name: 'UiDrawer',
  inheritAttrs: false,
  props: {
    modelValue: Boolean,
    title: String,
    size: [String, Number],
    direction: String,
    closeOnClickModal: { type: Boolean, default: false },
    withHeader: { type: Boolean, default: true },
    showMask: { type: Boolean, default: true },
    destroyOnClose: Boolean
  },
  emits: ['update:modelValue', 'close'],
  setup(props, { attrs, slots, emit }) {
    return () => {
      const placement =
        props.direction === 'ltr' ? 'left' : props.direction === 'ttb' ? 'top' : props.direction === 'btt' ? 'bottom' : 'right'
      const sizeVal = typeof props.size === 'number' ? `${props.size}px` : props.size || 'min(680px, 94vw)'
      const dimStyle = placement === 'top' || placement === 'bottom' ? { height: sizeVal } : { width: sizeVal, maxWidth: '94vw' }
      return h(
        DialogRoot,
        {
          open: props.modelValue,
          modal: props.showMask,
          'onUpdate:open': value => {
            emit('update:modelValue', value)
            if (!value) emit('close')
          }
        },
        {
          default: () =>
            props.modelValue
              ? h(DialogPortal, null, {
                  default: () => [
                    props.showMask ? h(DialogOverlay, { class: 'ui-overlay' }) : null,
                    h(
                      DialogContent,
                      {
                        ...attrs,
                        class: ['ui-drawer', `ui-drawer--${placement}`, !props.showMask && 'ui-drawer--floating', attrs.class],
                        style: { ...dimStyle, ...(attrs.style || {}) },
                        onPointerDownOutside: event => {
                          if (!props.closeOnClickModal || !props.showMask) event.preventDefault()
                        },
                        onInteractOutside: event => {
                          if (!props.closeOnClickModal || !props.showMask) event.preventDefault()
                        }
                      },
                      {
                        default: () => [
                          props.withHeader
                            ? h('header', { class: 'ui-drawer__header' }, [
                                slots.header
                                  ? slots.header()
                                  : h(DialogTitle, { class: 'ui-drawer__title' }, { default: () => props.title || '' }),
                                h(DialogClose, { class: 'ui-dialog__close', 'aria-label': '关闭抽屉' }, { default: () => h(X) })
                              ])
                            : null,
                          h('div', { class: 'ui-drawer__body' }, slots.default?.()),
                          slots.footer ? h('footer', { class: 'ui-drawer__footer' }, slots.footer()) : null
                        ]
                      }
                    )
                  ]
                })
              : null
        }
      )
    }
  }
})

export const UiPagination = defineComponent({
  name: 'UiPagination',
  inheritAttrs: false,
  props: {
    currentPage: { type: Number, default: 1 },
    pageSize: { type: Number, default: 10 },
    total: { type: Number, default: 0 },
    pageSizes: Array,
    layout: String,
    background: Boolean,
    small: Boolean
  },
  emits: ['update:currentPage', 'update:pageSize', 'current-change', 'size-change'],
  setup(props, { attrs, emit }) {
    const pageCount = computed(() => Math.max(1, Math.ceil((props.total || 0) / Math.max(1, props.pageSize || 10))))
    const go = next => {
      const target = Math.max(1, Math.min(pageCount.value, next))
      if (target === props.currentPage) return
      emit('update:currentPage', target)
      emit('current-change', target)
    }
    const pages = computed(() => {
      const total = pageCount.value
      const cur = props.currentPage
      if (total <= 7) return Array.from({ length: total }, (_, i) => i + 1)
      const list = [1]
      const start = Math.max(2, cur - 1)
      const end = Math.min(total - 1, cur + 1)
      if (start > 2) list.push('...')
      for (let i = start; i <= end; i++) list.push(i)
      if (end < total - 1) list.push('...')
      list.push(total)
      return list
    })

    return () => {
      const sizes = props.pageSizes?.length ? props.pageSizes : [10, 20, 50, 100]
      return h('nav', { ...attrs, class: ['ui-pagination', attrs.class], 'aria-label': '分页' }, [
        h(
          'button',
          {
            type: 'button',
            class: 'ui-page-btn',
            disabled: props.currentPage <= 1,
            'aria-label': '上一页',
            onClick: () => go(props.currentPage - 1)
          },
          [h(ChevronLeft)]
        ),
        ...pages.value.map((item, idx) =>
          item === '...'
            ? h('span', { key: `dots-${idx}`, class: 'ui-page-dots' }, '…')
            : h(
                'button',
                {
                  key: item,
                  type: 'button',
                  class: ['ui-page-btn', item === props.currentPage && 'is-active'],
                  'aria-current': item === props.currentPage ? 'page' : undefined,
                  onClick: () => go(item)
                },
                String(item)
              )
        ),
        h(
          'button',
          {
            type: 'button',
            class: 'ui-page-btn',
            disabled: props.currentPage >= pageCount.value,
            'aria-label': '下一页',
            onClick: () => go(props.currentPage + 1)
          },
          [h(ChevronRight)]
        ),
        props.pageSizes?.length
          ? h(
              'select',
              {
                class: 'ui-page-size',
                'aria-label': '每页条数',
                value: String(props.pageSize),
                onChange: event => {
                  const next = Number(event.target.value)
                  emit('update:pageSize', next)
                  emit('size-change', next)
                }
              },
              sizes.map(s => h('option', { key: s, value: String(s) }, `${s} / 页`))
            )
          : null
      ])
    }
  }
})

export const UiTabPane = defineComponent({
  name: 'UiTabPane',
  inheritAttrs: false,
  props: { name: [String, Number], label: String, disabled: Boolean, displayDirective: String },
  setup(_, { slots }) {
    return () => slots.default?.()
  }
})

export const UiTabs = defineComponent({
  name: 'UiTabs',
  inheritAttrs: false,
  props: { modelValue: [String, Number], type: String },
  emits: ['update:modelValue', 'tab-change', 'tab-click'],
  setup(props, { attrs, slots, emit }) {
    return () => {
      const panes = nested(slots.default?.())
        .filter(node => node.type === UiTabPane || node.type?.name === 'UiTabPane')
        .map(node => {
          const p = node.props || {}
          const key = String(p.name ?? p.label ?? '')
          return {
            key,
            rawKey: p.name ?? p.label ?? '',
            label: p.label || key,
            disabled: Boolean(p.disabled),
            keepMounted: p.displayDirective === 'show' || p['display-directive'] === 'show',
            render: () => node.children?.default?.()
          }
        })
      const activeKey = String(props.modelValue ?? panes[0]?.key ?? '')
      return h(
        TabsRoot,
        {
          ...attrs,
          class: ['ui-tabs', props.type === 'border-card' && 'ui-tabs--card', attrs.class],
          modelValue: activeKey,
          'onUpdate:modelValue': val => {
            const matched = panes.find(p => p.key === val)
            const next = matched ? matched.rawKey : val
            emit('update:modelValue', next)
            emit('tab-change', next)
            emit('tab-click', { props: { name: next } })
          }
        },
        {
          default: () => [
            h(
              TabsList,
              { class: 'ui-tabs__list' },
              {
                default: () =>
                  panes.map(pane =>
                    h(
                      TabsTrigger,
                      { key: pane.key, value: pane.key, disabled: pane.disabled, class: 'ui-tabs__trigger' },
                      { default: () => pane.label }
                    )
                  )
              }
            ),
            ...panes.map(pane =>
              h(
                TabsContent,
                {
                  key: pane.key,
                  value: pane.key,
                  forceMount: pane.keepMounted ? true : undefined,
                  class: 'ui-tabs__content'
                },
                { default: () => (pane.keepMounted || activeKey === pane.key ? pane.render() : null) }
              )
            )
          ]
        }
      )
    }
  }
})

export const UiCollapse = defineComponent({
  name: 'UiCollapse',
  inheritAttrs: false,
  props: { modelValue: [String, Array], accordion: Boolean },
  emits: ['update:modelValue'],
  setup(props, { attrs, slots, emit }) {
    return () =>
      h(
        AccordionRoot,
        {
          ...attrs,
          class: ['ui-collapse', attrs.class],
          type: props.accordion ? 'single' : 'multiple',
          collapsible: true,
          modelValue: props.modelValue,
          'onUpdate:modelValue': val => emit('update:modelValue', val)
        },
        slots
      )
  }
})

export const UiCollapseItem = defineComponent({
  name: 'UiCollapseItem',
  inheritAttrs: false,
  props: { title: String, name: [String, Number] },
  setup(props, { attrs, slots }) {
    return () =>
      h(
        AccordionItem,
        { ...attrs, value: String(props.name ?? props.title ?? ''), class: ['ui-collapse-item', attrs.class] },
        {
          default: () => [
            h(
              AccordionHeader,
              { class: 'ui-collapse-item__header' },
              {
                default: () =>
                  h(
                    AccordionTrigger,
                    { class: 'ui-collapse-item__trigger' },
                    {
                      default: () => [
                        h(ChevronRight, { class: 'ui-collapse-item__arrow', 'aria-hidden': 'true' }),
                        h('span', slots.title ? slots.title() : props.title)
                      ]
                    }
                  )
              }
            ),
            h(AccordionContent, { class: 'ui-collapse-item__content' }, { default: () => slots.default?.() })
          ]
        }
      )
  }
})

export const UiStep = defineComponent({
  name: 'UiStep',
  inheritAttrs: false,
  props: { title: String, description: String },
  setup() {
    return () => null
  }
})

export const UiSteps = defineComponent({
  name: 'UiSteps',
  inheritAttrs: false,
  props: { active: { type: Number, default: 1 }, direction: String },
  setup(props, { attrs, slots }) {
    return () => {
      const steps = nested(slots.default?.()).filter(node => node.type === UiStep || node.type?.name === 'UiStep')
      return h(
        'ol',
        { ...attrs, class: ['ui-steps', props.direction === 'vertical' && 'ui-steps--vertical', attrs.class] },
        steps.map((node, index) => {
          const num = index + 1
          const state = num < props.active ? 'done' : num === props.active ? 'active' : 'wait'
          return h('li', { key: num, class: ['ui-step', `is-${state}`] }, [
            h('span', { class: 'ui-step__num' }, state === 'done' ? h(Check) : String(num)),
            h('div', { class: 'ui-step__body' }, [
              h('strong', { class: 'ui-step__title' }, node.props?.title || ''),
              node.props?.description ? h('p', { class: 'ui-step__desc' }, node.props.description) : null
            ])
          ])
        })
      )
    }
  }
})

export const UiDropdownMenu = defineComponent({
  name: 'UiDropdownMenu',
  setup() {
    return () => null
  }
})

export const UiDropdownItem = defineComponent({
  name: 'UiDropdownItem',
  props: { command: String, disabled: Boolean },
  setup() {
    return () => null
  }
})

export const UiDropdown = defineComponent({
  name: 'UiDropdown',
  inheritAttrs: false,
  emits: ['command'],
  setup(_, { attrs, slots, emit }) {
    return () => {
      const menus = nested(slots.dropdown?.()).flatMap(node =>
        node.type === UiDropdownMenu || node.type?.name === 'UiDropdownMenu' ? nested(node.children?.default?.()) : [node]
      )
      const items = menus.filter(node => node.type === UiDropdownItem || node.type?.name === 'UiDropdownItem')
      const { class: triggerClass, style: triggerStyle } = attrs
      return h('div', { class: triggerClass, style: triggerStyle }, [
        h(DropdownMenuRoot, null, {
          default: () => [
            h(DropdownMenuTrigger, { asChild: true }, { default: () => slots.default?.() }),
            h(DropdownMenuPortal, null, {
              default: () =>
                h(
                  DropdownMenuContent,
                  { class: 'ui-dropdown-menu', align: 'end', sideOffset: 6 },
                  {
                    default: () =>
                      items.map((node, idx) =>
                        h(
                          DropdownMenuItem,
                          {
                            key: node.props?.command ?? idx,
                            disabled: Boolean(node.props?.disabled),
                            class: ['ui-dropdown-item', node.props?.disabled && 'is-disabled'],
                            onSelect: () => {
                              if (!node.props?.disabled) emit('command', node.props?.command)
                            }
                          },
                          {
                            default: () =>
                              h('span', { class: 'ui-dropdown-label' }, node.children?.default?.() || node.props?.command)
                          }
                        )
                      )
                  }
                )
            })
          ]
        })
      ])
    }
  }
})

export const UiConfigProvider = defineComponent({
  name: 'UiConfigProvider',
  inheritAttrs: false,
  setup(_, { attrs, slots }) {
    return () =>
      h(
        TooltipProvider,
        { delayDuration: 200 },
        {
          default: () =>
            h('div', { ...attrs, class: ['ui-config-provider', attrs.class] }, [slots.default?.(), h(UiFeedbackHost)])
        }
      )
  }
})

// 日期、时间与上传控件按需加载（见 heavy-controls.js）。
const heavy = name => defineAsyncComponent(() => import('./heavy-controls.js').then(module => module[name]))
export const UiTimePicker = heavy('UiTimePicker')
export const UiDateRange = heavy('UiDateRange')
export const UiDateTime = heavy('UiDateTime')
export const UiMonth = heavy('UiMonth')
const AsyncUpload = heavy('UiUpload')
export const UiUpload = defineComponent({
  name: 'UiUpload',
  inheritAttrs: false,
  setup(_, { attrs, slots, expose }) {
    const inner = ref(null)
    expose({ clearFiles: () => inner.value?.clearFiles?.() })
    return () => h(AsyncUpload, { ...attrs, ref: inner }, slots)
  }
})
