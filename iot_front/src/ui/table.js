import { Comment, Fragment, computed, defineComponent, h, nextTick, onBeforeUnmount, onMounted, onUpdated, ref, watch } from 'vue'
import { ChevronDown, ChevronRight } from '@lucide/vue'
import { UiCheckbox, UiEmpty } from './core-controls.js'

const narrowQuery = typeof window !== 'undefined' && window.matchMedia ? window.matchMedia('(max-width: 767px)') : null
const narrow = ref(Boolean(narrowQuery?.matches))
narrowQuery?.addEventListener?.('change', event => {
  narrow.value = event.matches
})

function collectColumns(nodes, result = []) {
  for (const node of nodes || []) {
    if (!node || node.type === Comment) continue
    if (Array.isArray(node)) {
      collectColumns(node, result)
      continue
    }
    if (node.type === Fragment) {
      collectColumns(node.children, result)
      continue
    }
    if (node.type?.name === 'UiTableColumn') result.push(node)
  }
  return result
}

function readCell(row, key) {
  return (
    String(key || '')
      .split('.')
      .reduce((value, part) => value?.[part], row) ?? ''
  )
}

export const UiTable = defineComponent({
  name: 'UiTable',
  inheritAttrs: false,
  props: {
    data: { type: Array, default: () => [] },
    stripe: Boolean,
    border: Boolean,
    rowKey: [String, Function],
    rowClassName: Function,
    emptyText: String,
    maxHeight: [String, Number],
    size: String,
    loading: Boolean,
    checkedRowKeys: Array,
    cards: { type: Boolean, default: true }
  },
  emits: ['selection-change', 'update:checkedRowKeys'],
  setup(props, { attrs, slots, emit }) {
    const internalKeys = ref([])
    const expandedKeys = ref(new Set())
    const scrollRef = ref(null)
    const hasScrollLeft = ref(false)
    const hasScrollRight = ref(false)
    let resizeObserver = null

    function syncScrollShadow() {
      const el = scrollRef.value
      if (!el) {
        hasScrollLeft.value = false
        hasScrollRight.value = false
        return
      }
      const maxScroll = Math.max(0, el.scrollWidth - el.clientWidth)
      hasScrollLeft.value = el.scrollLeft > 2
      hasScrollRight.value = maxScroll > 2 && el.scrollLeft < maxScroll - 2
    }

    onMounted(() => {
      syncScrollShadow()
      if (typeof ResizeObserver !== 'undefined' && scrollRef.value) {
        resizeObserver = new ResizeObserver(syncScrollShadow)
        resizeObserver.observe(scrollRef.value)
        if (scrollRef.value.firstElementChild) resizeObserver.observe(scrollRef.value.firstElementChild)
      }
    })
    onUpdated(async () => {
      await nextTick()
      syncScrollShadow()
    })
    watch(
      () => props.data?.length,
      async () => {
        await nextTick()
        syncScrollShadow()
      }
    )
    onBeforeUnmount(() => resizeObserver?.disconnect())

    const keyOf = (row, index) =>
      typeof props.rowKey === 'function' ? props.rowKey(row) : (row?.[props.rowKey || 'id'] ?? row?.messageId ?? index)

    const selectedKeys = computed(() => (Array.isArray(props.checkedRowKeys) ? props.checkedRowKeys : internalKeys.value))

    function updateKeys(keys) {
      internalKeys.value = keys
      emit('update:checkedRowKeys', keys)
      const set = new Set(keys)
      emit(
        'selection-change',
        props.data.filter((row, index) => set.has(keyOf(row, index)))
      )
    }

    function toggleExpand(k) {
      const next = new Set(expandedKeys.value)
      if (next.has(k)) next.delete(k)
      else next.add(k)
      expandedKeys.value = next
    }

    function renderCards(columns) {
      const body = props.data.length
        ? props.data.map((row, index) => {
            const extra = attrs.rowProps?.(row, index) || {}
            const className = props.rowClassName?.({ row, rowIndex: index })
            const fields = columns.filter(column => typeof column.title === 'string' && column.title)
            const actions = columns.filter(column => typeof column.title === 'string' && !column.title)
            return h('article', { ...extra, key: keyOf(row, index), class: ['ui-table-card', className, extra.class] }, [
              h(
                'dl',
                fields.map(column =>
                  h('div', { class: 'ui-table-card__field' }, [h('dt', column.title), h('dd', column.render(row, index))])
                )
              ),
              ...actions.map(column => h('div', { class: 'ui-table-card__actions' }, column.render(row, index)))
            ])
          })
        : [
            slots.empty
              ? slots.empty()
              : h(UiEmpty, { description: props.loading ? '加载中' : props.emptyText || '暂无数据' })
          ]
      return h('div', { class: ['ui-table', 'ui-table-cards', attrs.class], 'aria-busy': props.loading ? 'true' : undefined }, body)
    }

    return () => {
      const columns = collectColumns(slots.default?.()).map((node, index) => {
        const field = node.props || {}
        if (field.type === 'selection') return { type: 'selection', key: '__selection__', width: Number(field.width) || 44 }
        if (field.type === 'expand')
          return {
            type: 'expand',
            key: '__expand__',
            width: Number(field.width) || 44,
            renderExpand: (row, rowIndex) => node.children?.default?.({ row, $index: rowIndex })
          }
        return {
          key: field.prop || `column-${index}`,
          title: node.children?.header ? () => node.children.header() : field.label || '',
          width: field.width ? Number(field.width) : undefined,
          minWidth: field.minWidth ? Number(field.minWidth) : undefined,
          align: field.align || 'left',
          fixed: narrow.value ? undefined : field.fixed || undefined,
          ellipsis: Boolean(field.showOverflowTooltip || field['show-overflow-tooltip']),
          render: (row, rowIndex) => (node.children?.default ? node.children.default({ row, $index: rowIndex }) : readCell(row, field.prop)),
          rawText: row => (field.prop ? String(readCell(row, field.prop) ?? '') : '')
        }
      })

      if (narrow.value && props.cards && !columns.some(column => column.type)) return renderCards(columns)

      const allRowKeys = props.data.map((row, idx) => keyOf(row, idx))
      const selectedSet = new Set(selectedKeys.value)
      const selectedCount = allRowKeys.filter(k => selectedSet.has(k)).length
      const allSelected = allRowKeys.length > 0 && selectedCount === allRowKeys.length
      const someSelected = selectedCount > 0 && !allSelected
      const minTableWidth = columns.reduce((total, col) => total + (col.width || col.minWidth || 120), 0)
      const maxH = typeof props.maxHeight === 'number' ? `${props.maxHeight}px` : props.maxHeight

      const colStyle = col => ({
        width: col.width ? `${col.width}px` : undefined,
        minWidth: col.minWidth ? `${col.minWidth}px` : undefined,
        textAlign: col.align || 'left'
      })

      const fixedClass = col => (col.fixed === 'right' ? 'is-fixed-right' : col.fixed === 'left' ? 'is-fixed-left' : '')

      const tbodyRows = []
      if (props.data.length) {
        props.data.forEach((row, rowIndex) => {
          const rk = keyOf(row, rowIndex)
          const extra = attrs.rowProps?.(row, rowIndex) || {}
          const customClass = props.rowClassName?.({ row, rowIndex })
          const expandCol = columns.find(c => c.type === 'expand')
          const isExpanded = expandCol && expandedKeys.value.has(rk)

          tbodyRows.push(
            h(
              'tr',
              {
                ...extra,
                key: rk,
                class: ['ui-table__tr', props.stripe && rowIndex % 2 === 1 && 'is-striped', customClass, extra.class]
              },
              columns.map(col => {
                if (col.type === 'selection') {
                  return h('td', { key: col.key, class: 'ui-table__td ui-table__td--center', style: colStyle(col) }, [
                    h(UiCheckbox, {
                      modelValue: selectedSet.has(rk),
                      'aria-label': `选择第 ${rowIndex + 1} 行`,
                      'onUpdate:modelValue': checked => {
                        const next = new Set(selectedKeys.value)
                        if (checked) next.add(rk)
                        else next.delete(rk)
                        updateKeys([...next])
                      }
                    })
                  ])
                }
                if (col.type === 'expand') {
                  return h('td', { key: col.key, class: 'ui-table__td ui-table__td--center', style: colStyle(col) }, [
                    h(
                      'button',
                      {
                        type: 'button',
                        class: 'ui-table__expand-btn',
                        'aria-expanded': isExpanded ? 'true' : 'false',
                        'aria-label': isExpanded ? '收起详情' : '展开详情',
                        onClick: () => toggleExpand(rk)
                      },
                      [h(isExpanded ? ChevronDown : ChevronRight)]
                    )
                  ])
                }
                const content = col.render(row, rowIndex)
                const titleAttr = col.ellipsis ? col.rawText(row) || undefined : undefined
                return h(
                  'td',
                  {
                    key: col.key,
                    class: ['ui-table__td', col.ellipsis && 'is-ellipsis', fixedClass(col)],
                    style: colStyle(col),
                    title: titleAttr
                  },
                  content
                )
              })
            )
          )

          if (isExpanded) {
            tbodyRows.push(
              h('tr', { key: `${rk}__expand`, class: 'ui-table__expand-row' }, [
                h('td', { colspan: columns.length, class: 'ui-table__expand-cell' }, expandCol.renderExpand(row, rowIndex))
              ])
            )
          }
        })
      }

      const { rowProps: _rp, class: cls, style, ...restAttrs } = attrs
      return h(
        'div',
        {
          ...restAttrs,
          style,
          class: [
            'ui-table',
            props.border && 'ui-table--bordered',
            props.size === 'small' && 'ui-table--small',
            props.loading && 'ui-loading',
            hasScrollLeft.value && 'has-scroll-left',
            hasScrollRight.value && 'has-scroll-right',
            cls
          ],
          'aria-busy': props.loading ? 'true' : undefined
        },
        [
          h(
            'div',
            {
              ref: scrollRef,
              class: 'ui-table__scroll',
              style: maxH ? { maxHeight: maxH } : undefined,
              onScroll: syncScrollShadow
            },
            [
            h('table', { class: 'ui-table__el', style: { minWidth: `${minTableWidth}px` } }, [
              h('thead', { class: 'ui-table__thead' }, [
                h(
                  'tr',
                  null,
                  columns.map(col => {
                    if (col.type === 'selection') {
                      return h('th', { key: col.key, class: 'ui-table__th ui-table__td--center', style: colStyle(col) }, [
                        h(UiCheckbox, {
                          modelValue: allSelected,
                          indeterminate: someSelected,
                          'aria-label': '全选',
                          'onUpdate:modelValue': checked => updateKeys(checked ? [...allRowKeys] : [])
                        })
                      ])
                    }
                    if (col.type === 'expand') {
                      return h('th', { key: col.key, class: 'ui-table__th', style: colStyle(col) })
                    }
                    return h(
                      'th',
                      { key: col.key, class: ['ui-table__th', fixedClass(col)], style: colStyle(col) },
                      typeof col.title === 'function' ? col.title() : col.title
                    )
                  })
                )
              ]),
              tbodyRows.length ? h('tbody', { class: 'ui-table__tbody' }, tbodyRows) : null
            ]),
            !tbodyRows.length
              ? h('div', { class: 'ui-table__empty' }, [
                  slots.empty ? slots.empty() : h(UiEmpty, { description: props.emptyText || '暂无数据' })
                ])
              : null
          ])
        ]
      )
    }
  }
})
