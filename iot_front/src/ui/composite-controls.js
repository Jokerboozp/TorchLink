import { Comment, Fragment, defineAsyncComponent, defineComponent, h, ref } from 'vue'
import { darkThemeOverrides, themeOverrides } from '../theme/naive.js'
import { isDark } from '../theme/mode.js' /* 全站主题由 theme/tokens.css 生成。 */
import { darkThemeRef, dateLocaleRef } from './naive-async.js'
import {
  NCollapse,
  NCollapseItem,
  NConfigProvider,
  NDrawer,
  NDrawerContent,
  NDropdown,
  NModal,
  NPagination,
  NSelect,
  NStep,
  NSteps,
  NTabPane,
  NTabs,
  zhCN
} from 'naive-ui'

function nested(nodes, result = []) {
  /* 展开 Vue 条件节点与列表片段。 */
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
  /* 选项只供下拉框读取参数。 */
  name: 'UiOption',
  props: { label: String, value: [String, Number, Boolean], disabled: Boolean },
  setup() {
    return () => null
  }
})

export const UiSelect = defineComponent({
  name: 'UiSelect',
  inheritAttrs: false /* 明确转发样式与无障碍属性。 */,
  props: {
    modelValue: [String, Number, Boolean, Array],
    multiple: Boolean,
    filterable: Boolean,
    clearable: Boolean,
    disabled: Boolean,
    placeholder: String,
    collapseTags: Boolean,
    collapseTagsTooltip: Boolean,
    allowCreate: Boolean
  },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, slots, emit }) {
    return () => {
      const booleanKey = value =>
        value === true
          ? '__ui_boolean_true__'
          : value === false
            ? '__ui_boolean_false__'
            : value /* 布尔选项转成 Naive UI 接受的字符串键。 */
      const restoreValue = value =>
        value === '__ui_boolean_true__' ? true : value === '__ui_boolean_false__' ? false : value /* 对业务继续返回布尔值。 */
      const options = nested(slots.default?.())
        .filter(node => node.type === UiOption || node.type?.name === 'UiOption')
        .map(node => ({
          label: node.props?.label ?? String(node.props?.value ?? ''),
          value: booleanKey(node.props?.value),
          disabled: node.props?.disabled
        }))
      const selected = Array.isArray(props.modelValue) ? props.modelValue.map(booleanKey) : booleanKey(props.modelValue)
      return h(NSelect, {
        ...attrs,
        class: ['ui-select', attrs.class],
        value: selected === '' ? null : selected,
        multiple: props.multiple,
        filterable: props.filterable,
        clearable: props.clearable,
        disabled: props.disabled,
        placeholder: props.placeholder,
        tag: props.allowCreate,
        maxTagCount: props.collapseTags ? 'responsive' : undefined,
        options,
        'onUpdate:value': value => {
          const next = value == null && !props.multiple ? '' : Array.isArray(value) ? value.map(restoreValue) : restoreValue(value)
          emit('update:modelValue', next)
          emit('change', next)
        }
      }) /* 将 allow-create 对应到 Naive UI 的自由输入功能。 */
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
    // 默认不随遮罩点击关闭：一次误点不应丢掉填到一半的表单；只读弹窗可显式开启。
    closeOnClickModal: { type: Boolean, default: false },
    closeOnPressEscape: { type: Boolean, default: true },
    showClose: { type: Boolean, default: true },
    destroyOnClose: Boolean,
    top: String
  },
  emits: ['update:modelValue', 'close', 'closed'],
  setup(props, { attrs, slots, emit }) {
    return () =>
      h(
        NModal,
        {
          ...attrs,
          class: ['ui-dialog', attrs.class],
          show: props.modelValue,
          preset: 'card',
          title: props.title,
          style: { width: props.width || 'min(680px, 94vw)', maxWidth: '94vw', ...attrs.style },
          maskClosable: props.closeOnClickModal,
          closeOnEsc: props.closeOnPressEscape,
          closable: props.showClose,
          displayDirective: props.destroyOnClose ? 'if' : 'show',
          'onUpdate:show': value => emit('update:modelValue', value),
          onClose: () => emit('close'),
          onAfterLeave: () => emit('closed')
        },
        slots
      )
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
    withHeader: { type: Boolean, default: true }
  },
  emits: ['update:modelValue', 'close'],
  setup(props, { attrs, slots, emit }) {
    return () =>
      h(
        NDrawer,
        {
          ...attrs,
          class: ['ui-drawer', attrs.class],
          show: props.modelValue,
          width: props.size || 'min(680px, 94vw)',
          placement:
            props.direction === 'ltr' ? 'left' : props.direction === 'ttb' ? 'top' : props.direction === 'btt' ? 'bottom' : 'right',
          maskClosable: props.closeOnClickModal,
          'onUpdate:show': value => {
            emit('update:modelValue', value)
            if (!value) emit('close')
          }
        },
        { default: () => h(NDrawerContent, { title: props.withHeader ? props.title : undefined, closable: props.withHeader }, slots) }
      )
  } /* 关闭请求直接通知使用固定 model-value 的业务页面。 */
})

export const UiPagination = defineComponent({
  name: 'UiPagination',
  inheritAttrs: false,
  props: {
    currentPage: { type: Number, default: 1 },
    pageSize: { type: Number, default: 20 },
    total: { type: Number, default: 0 },
    pageSizes: Array,
    layout: String,
    background: Boolean,
    small: Boolean
  },
  emits: ['update:currentPage', 'update:pageSize', 'current-change', 'size-change'],
  setup(props, { attrs, emit }) {
    return () =>
      h(NPagination, {
        ...attrs,
        class: ['ui-pagination', attrs.class],
        page: props.currentPage,
        pageSize: props.pageSize,
        itemCount: props.total,
        pageSizes: props.pageSizes || [10, 20, 50, 100],
        showSizePicker: Boolean(props.pageSizes?.length),
        showQuickJumper: props.layout?.includes('jumper'),
        'onUpdate:page': value => {
          emit('update:currentPage', value)
          emit('current-change', value)
        },
        'onUpdate:pageSize': value => {
          emit('update:pageSize', value)
          emit('size-change', value)
        }
      })
  }
})

export const UiTabs = defineComponent({
  name: 'UiTabs',
  inheritAttrs: false,
  props: { modelValue: [String, Number], type: String },
  emits: ['update:modelValue', 'tab-change', 'tab-click'],
  setup(props, { attrs, slots, emit }) {
    return () => {
      /* 把业务页签声明转换为 Naive UI 直接子节点。 */
      const panes = nested(slots.default?.())
        .filter(node => node.type === UiTabPane || node.type?.name === 'UiTabPane')
        .map(node => {
          const { label, ...paneProps } = node.props || {}
          return h(
            NTabPane,
            { ...paneProps, name: paneProps.name || label, tab: label },
            { ...(node.children?.default ? { default: node.children.default } : {}), tab: () => label }
          )
        }) /* 明确提供页签标题插槽，避免空白页签。 */
      return h(
        NTabs,
        {
          ...attrs,
          class: ['ui-tabs', attrs.class],
          value: props.modelValue,
          type: props.type === 'border-card' ? 'card' : 'line',
          size: 'medium',
          'onUpdate:value': value => {
            emit('update:modelValue', value)
            emit('tab-change', value)
            emit('tab-click', { props: { name: value } })
          }
        },
        { default: () => panes }
      )
    }
  }
})

export const UiTabPane = defineComponent({
  name: 'UiTabPane',
  inheritAttrs: false,
  props: { name: [String, Number], label: String, disabled: Boolean },
  setup(props, { attrs, slots }) {
    return () => h(NTabPane, { ...attrs, name: props.name || props.label, tab: props.label, disabled: props.disabled }, slots)
  }
})

export const UiCollapse = defineComponent({
  name: 'UiCollapse',
  inheritAttrs: false,
  setup(_, { attrs, slots }) {
    return () => h(NCollapse, { ...attrs, class: ['ui-collapse', attrs.class] }, slots)
  }
})

export const UiCollapseItem = defineComponent({
  name: 'UiCollapseItem',
  inheritAttrs: false,
  props: { title: String, name: [String, Number] },
  setup(props, { attrs, slots }) {
    return () => h(NCollapseItem, { ...attrs, title: props.title, name: props.name }, slots)
  }
})

export const UiSteps = defineComponent({
  name: 'UiSteps',
  inheritAttrs: false,
  props: { active: Number, direction: String },
  setup(props, { attrs, slots }) {
    return () => h(NSteps, { ...attrs, current: props.active, vertical: props.direction === 'vertical' }, slots)
  }
})

export const UiStep = defineComponent({
  name: 'UiStep',
  inheritAttrs: false,
  props: { title: String, description: String },
  setup(props, { attrs, slots }) {
    return () => h(NStep, { ...attrs, title: props.title, description: props.description }, slots)
  }
})

export const UiDropdownMenu = defineComponent({
  name: 'UiDropdownMenu',
  setup() {
    return () => null
  }
}) /* 菜单容器只供下拉组件读取。 */
export const UiDropdownItem = defineComponent({
  name: 'UiDropdownItem',
  props: { command: String, disabled: Boolean },
  setup() {
    return () => null
  }
}) /* 菜单项只供下拉组件读取。 */

export const UiDropdown = defineComponent({
  name: 'UiDropdown',
  inheritAttrs: false,
  emits: ['command'],
  setup(_, { attrs, slots, emit }) {
    return () => {
      const menus = nested(slots.dropdown?.()).flatMap(node =>
        node.type === UiDropdownMenu || node.type?.name === 'UiDropdownMenu' ? nested(node.children?.default?.()) : [node]
      )
      const options = menus
        .filter(node => node.type === UiDropdownItem || node.type?.name === 'UiDropdownItem')
        .map(node => ({
          key: node.props?.command,
          label: () => h('span', { class: 'ui-dropdown-label' }, node.children?.default?.() || node.props?.command),
          disabled: node.props?.disabled
        })) /* 图标与文字作为同一行菜单标签。 */
      const { class: triggerClass, style: triggerStyle, ...dropdownAttrs } = attrs /* 触发器布局类不能传到弹出的菜单。 */
      return h('div', { class: triggerClass, style: triggerStyle }, [
        h(
          NDropdown,
          { ...dropdownAttrs, options, trigger: 'click', onSelect: key => emit('command', key) },
          { default: () => slots.default?.() }
        )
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
        NConfigProvider,
        {
          ...attrs,
          locale: zhCN,
          dateLocale: dateLocaleRef.value,
          theme: isDark.value ? darkThemeRef.value : null,
          themeOverrides: isDark.value ? darkThemeOverrides : themeOverrides
        },
        slots
      )
  }
})

// 日期、时间与上传控件按需加载（见 heavy-controls.js）。
const heavy = name => defineAsyncComponent(() => import('./heavy-controls.js').then(module => module[name]))
export const UiDatePicker = heavy('UiDatePicker')
export const UiTimePicker = heavy('UiTimePicker')
export const UiDateRange = heavy('UiDateRange')
export const UiDateTime = heavy('UiDateTime')
export const UiMonth = heavy('UiMonth')
// 页面通过模板引用调用 clearFiles；外层同步组件转发到加载后的上传控件。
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
