import { defineAsyncComponent, defineComponent } from 'vue'
import * as core from './core-controls'
import * as composite from './composite-controls'

// 列声明本身不依赖表格库，保持同步以便 UiTable 同步收集列配置；UiTable 按需异步加载 naive-table 块。
const UiTableColumn = defineComponent({
  name: 'UiTableColumn',
  props: ['type', 'prop', 'label', 'width', 'minWidth', 'align', 'fixed', 'showOverflowTooltip'],
  setup() {
    return () => null
  }
})
const UiTable = defineAsyncComponent(() => import('./table').then(module => module.UiTable))

function setLoading(element, value) {
  element.classList.toggle('ui-loading', Boolean(value))
}

const loadingDirective = {
  mounted: (element, binding) => setLoading(element, binding.value),
  updated: (element, binding) => setLoading(element, binding.value)
}

export function installUi(app) {
  for (const [name, component] of Object.entries({ ...core, ...composite, UiTable, UiTableColumn })) app.component(name, component)
  app.directive('loading', loadingDirective)
}
