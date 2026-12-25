import { computed, defineComponent, h, ref, watch } from 'vue'
import { Calendar, ChevronLeft, ChevronRight, Clock, X } from '@lucide/vue'
import { PopoverContent, PopoverPortal, PopoverRoot, PopoverTrigger } from 'reka-ui'

const pad2 = n => String(n).padStart(2, '0')
const WEEKDAYS = ['一', '二', '三', '四', '五', '六', '日']
const HOURS = Array.from({ length: 24 }, (_, i) => i)
const MINUTES = Array.from({ length: 60 }, (_, i) => i)

function formatDateTime(ms) {
  if (ms == null || Number.isNaN(Number(ms))) return ''
  const d = new Date(Number(ms))
  if (Number.isNaN(d.getTime())) return ''
  return `${d.getFullYear()}/${pad2(d.getMonth() + 1)}/${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`
}

function sameDay(a, b) {
  return a && b && a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate()
}

function startOfDayMs(d) {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
}

function buildMonthGrid(year, month) {
  const first = new Date(year, month, 1)
  const offset = (first.getDay() + 6) % 7 // Monday = 0
  const cells = []
  for (let i = 0; i < 42; i++) {
    const date = new Date(year, month, 1 - offset + i)
    cells.push({
      date,
      day: date.getDate(),
      outside: date.getMonth() !== month,
      key: `${date.getFullYear()}-${date.getMonth()}-${date.getDate()}`
    })
  }
  return cells
}

function renderTimeRow(hour, minute, onHour, onMinute) {
  return h('div', { class: 'ui-picker-time-row' }, [
    h('span', { class: 'ui-picker-time-row__label' }, '时间'),
    h(
      'select',
      {
        class: 'ui-picker-time-select',
        value: String(hour),
        'aria-label': '小时',
        onChange: e => onHour(Number(e.target.value))
      },
      HOURS.map(v => h('option', { key: v, value: String(v) }, `${pad2(v)} 时`))
    ),
    h('span', { class: 'ui-picker-time-row__colon' }, ':'),
    h(
      'select',
      {
        class: 'ui-picker-time-select',
        value: String(minute),
        'aria-label': '分钟',
        onChange: e => onMinute(Number(e.target.value))
      },
      MINUTES.map(v => h('option', { key: v, value: String(v) }, `${pad2(v)} 分`))
    )
  ])
}

function renderCalendar({ viewYear, viewMonth, onPrev, onNext, selectedDate, rangeStart, rangeEnd, isDisabled, onSelect }) {
  const today = new Date()
  const cells = buildMonthGrid(viewYear, viewMonth)
  const rs = rangeStart ? startOfDayMs(rangeStart) : null
  const re = rangeEnd ? startOfDayMs(rangeEnd) : null
  const lo = rs != null && re != null ? Math.min(rs, re) : rs
  const hi = rs != null && re != null ? Math.max(rs, re) : re

  return h('div', { class: 'ui-cal' }, [
    h('div', { class: 'ui-cal__head' }, [
      h('button', { type: 'button', class: 'ui-cal__nav', 'aria-label': '上个月', onClick: onPrev }, [h(ChevronLeft)]),
      h('span', { class: 'ui-cal__title' }, `${viewYear} 年 ${viewMonth + 1} 月`),
      h('button', { type: 'button', class: 'ui-cal__nav', 'aria-label': '下个月', onClick: onNext }, [h(ChevronRight)])
    ]),
    h(
      'div',
      { class: 'ui-cal__weekdays' },
      WEEKDAYS.map(w => h('span', { key: w }, w))
    ),
    h(
      'div',
      { class: 'ui-cal__grid' },
      cells.map(cell => {
        const dayMs = startOfDayMs(cell.date)
        const disabled = isDisabled ? isDisabled(cell.date) : false
        const selected =
          sameDay(cell.date, selectedDate) || sameDay(cell.date, rangeStart) || sameDay(cell.date, rangeEnd)
        const inRange = lo != null && hi != null && dayMs > lo && dayMs < hi
        return h(
          'button',
          {
            key: cell.key,
            type: 'button',
            disabled,
            class: [
              'ui-cal__day',
              cell.outside && 'is-outside',
              sameDay(cell.date, today) && 'is-today',
              selected && 'is-selected',
              inRange && 'is-in-range'
            ],
            onClick: () => !disabled && onSelect(cell.date)
          },
          String(cell.day)
        )
      })
    )
  ])
}

export const UiTimePicker = defineComponent({
  name: 'UiTimePicker',
  inheritAttrs: false,
  props: { modelValue: String, valueFormat: String, format: String, placeholder: String, clearable: Boolean, disabled: Boolean },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, emit }) {
    const open = ref(false)
    const parts = computed(() => {
      const m = String(props.modelValue || '').match(/^(\d{1,2}):(\d{1,2})/)
      return m ? [Math.min(23, Number(m[1])), Math.min(59, Number(m[2]))] : [null, null]
    })
    const setTime = (hh, mm) => {
      const val = `${pad2(hh)}:${pad2(mm)}`
      emit('update:modelValue', val)
      emit('change', val)
    }
    const clear = e => {
      e.stopPropagation()
      emit('update:modelValue', '')
      emit('change', '')
    }
    return () => {
      const [hh, mm] = parts.value
      const hasVal = Boolean(props.modelValue)
      return h(
        PopoverRoot,
        {
          open: open.value && !props.disabled,
          'onUpdate:open': v => {
            if (!props.disabled) open.value = v
          }
        },
        {
          default: () => [
            h(
              PopoverTrigger,
              { asChild: true },
              {
                default: () =>
                  h(
                    'div',
                    {
                      ...attrs,
                      role: 'button',
                      tabindex: props.disabled ? -1 : 0,
                      'aria-label': attrs['aria-label'] || props.placeholder || '选择时间',
                      class: [
                        'ui-time-picker',
                        'ui-picker-box',
                        open.value && 'is-open',
                        props.disabled && 'is-disabled',
                        attrs.class
                      ]
                    },
                    [
                      h(Clock, { class: 'ui-picker-box__icon', 'aria-hidden': 'true' }),
                      h('span', { class: ['ui-picker-box__text', !hasVal && 'is-placeholder'] }, hasVal ? props.modelValue : props.placeholder || '选择时间'),
                      props.clearable && hasVal && !props.disabled
                        ? h('button', { type: 'button', class: 'ui-input__action', 'aria-label': '清空时间', onClick: clear }, [h(X)])
                        : null
                    ]
                  )
              }
            ),
            h(PopoverPortal, null, {
              default: () =>
                h(
                  PopoverContent,
                  { class: 'ui-picker-popover ui-picker-popover--time', sideOffset: 6, align: 'start' },
                  {
                    default: () => [
                      h('div', { class: 'ui-time-cols' }, [
                        h('div', { class: 'ui-time-col' }, [
                          h('div', { class: 'ui-time-col__head' }, '时'),
                          h(
                            'div',
                            { class: 'ui-time-col__list' },
                            HOURS.map(v =>
                              h(
                                'button',
                                {
                                  key: v,
                                  type: 'button',
                                  class: ['ui-time-col__item', hh === v && 'is-selected'],
                                  onClick: () => setTime(v, mm ?? 0)
                                },
                                pad2(v)
                              )
                            )
                          )
                        ]),
                        h('div', { class: 'ui-time-col' }, [
                          h('div', { class: 'ui-time-col__head' }, '分'),
                          h(
                            'div',
                            { class: 'ui-time-col__list' },
                            MINUTES.map(v =>
                              h(
                                'button',
                                {
                                  key: v,
                                  type: 'button',
                                  class: ['ui-time-col__item', mm === v && 'is-selected'],
                                  onClick: () => setTime(hh ?? 0, v)
                                },
                                pad2(v)
                              )
                            )
                          )
                        ])
                      ]),
                      h('div', { class: 'ui-picker-footer' }, [
                        h(
                          'button',
                          {
                            type: 'button',
                            class: 'ui-picker-link',
                            onClick: () => {
                              const now = new Date()
                              setTime(now.getHours(), now.getMinutes())
                            }
                          },
                          '此刻'
                        ),
                        h(
                          'button',
                          {
                            type: 'button',
                            class: 'ui-picker-confirm',
                            onClick: () => {
                              open.value = false
                            }
                          },
                          '确定'
                        )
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

export const UiDateRange = defineComponent({
  name: 'UiDateRange',
  inheritAttrs: false,
  props: { modelValue: Array, clearable: Boolean, disabled: Boolean, disableFuture: Boolean },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, emit }) {
    const open = ref(false)
    const activeEnd = ref('start') // 'start' | 'end'
    const draftStart = ref(null)
    const draftEnd = ref(null)
    const nowInit = new Date()
    const viewYear = ref(nowInit.getFullYear())
    const viewMonth = ref(nowInit.getMonth())

    const syncFromModel = () => {
      const s = Array.isArray(props.modelValue) && props.modelValue[0] != null ? new Date(Number(props.modelValue[0])) : null
      const e = Array.isArray(props.modelValue) && props.modelValue[1] != null ? new Date(Number(props.modelValue[1])) : null
      draftStart.value = s && !Number.isNaN(s.getTime()) ? s : null
      draftEnd.value = e && !Number.isNaN(e.getTime()) ? e : null
      const anchor = draftStart.value || new Date()
      viewYear.value = anchor.getFullYear()
      viewMonth.value = anchor.getMonth()
      activeEnd.value = 'start'
    }

    watch(open, v => {
      if (v) syncFromModel()
    })

    const shiftMonth = delta => {
      const d = new Date(viewYear.value, viewMonth.value + delta, 1)
      viewYear.value = d.getFullYear()
      viewMonth.value = d.getMonth()
    }

    const commit = (s, e) => {
      if (!s && !e) {
        emit('update:modelValue', null)
        emit('change', null)
      } else {
        const msA = (s || e).getTime()
        const msB = (e || s).getTime()
        const pair = msA <= msB ? [msA, msB] : [msB, msA]
        emit('update:modelValue', pair)
        emit('change', pair)
      }
      open.value = false
    }

    const applyShortcut = msAgo => {
      const end = new Date()
      const start = new Date(end.getTime() - msAgo)
      commit(start, end)
    }

    const clear = e => {
      e.stopPropagation()
      emit('update:modelValue', null)
      emit('change', null)
    }

    return () => {
      const startMs = Array.isArray(props.modelValue) ? props.modelValue[0] : null
      const endMs = Array.isArray(props.modelValue) ? props.modelValue[1] : null
      const hasVal = startMs != null || endMs != null
      const activeDate = activeEnd.value === 'start' ? draftStart.value : draftEnd.value
      const curHour = activeDate ? activeDate.getHours() : activeEnd.value === 'start' ? 0 : 23
      const curMin = activeDate ? activeDate.getMinutes() : activeEnd.value === 'start' ? 0 : 59

      const setActiveDate = date => {
        const next = new Date(date.getFullYear(), date.getMonth(), date.getDate(), curHour, curMin, 0, 0)
        if (activeEnd.value === 'start') {
          draftStart.value = next
          if (!draftEnd.value) activeEnd.value = 'end'
        } else {
          draftEnd.value = next
        }
      }
      const setTimePart = (hh, mm) => {
        const base = activeDate || new Date()
        const next = new Date(base.getFullYear(), base.getMonth(), base.getDate(), hh, mm, 0, 0)
        if (activeEnd.value === 'start') draftStart.value = next
        else draftEnd.value = next
      }

      return h(
        PopoverRoot,
        {
          open: open.value && !props.disabled,
          'onUpdate:open': v => {
            if (!props.disabled) open.value = v
          }
        },
        {
          default: () => [
            h(
              PopoverTrigger,
              { asChild: true },
              {
                default: () =>
                  h(
                    'div',
                    {
                      ...attrs,
                      role: 'button',
                      tabindex: props.disabled ? -1 : 0,
                      'aria-label': attrs['aria-label'] || '选择时间范围',
                      class: [
                        'ui-date-range',
                        'ui-picker-box',
                        open.value && 'is-open',
                        props.disabled && 'is-disabled',
                        attrs.class
                      ]
                    },
                    [
                      h(Calendar, { class: 'ui-picker-box__icon', 'aria-hidden': 'true' }),
                      h('span', { class: ['ui-picker-box__text', !hasVal && 'is-placeholder'] }, [
                        hasVal
                          ? [
                              h('span', null, formatDateTime(startMs) || '开始时间'),
                              h('span', { class: 'ui-date-range__sep', 'aria-hidden': 'true' }, ' → '),
                              h('span', null, formatDateTime(endMs) || '结束时间')
                            ]
                          : '开始时间 → 结束时间'
                      ]),
                      props.clearable && hasVal && !props.disabled
                        ? h('button', { type: 'button', class: 'ui-input__action', 'aria-label': '清空时间范围', onClick: clear }, [h(X)])
                        : null
                    ]
                  )
              }
            ),
            h(PopoverPortal, null, {
              default: () =>
                h(
                  PopoverContent,
                  { class: 'ui-picker-popover', sideOffset: 6, align: 'start' },
                  {
                    default: () => [
                      h('div', { class: 'ui-picker-range-tabs' }, [
                        h(
                          'button',
                          {
                            type: 'button',
                            class: ['ui-picker-range-tab', activeEnd.value === 'start' && 'is-active'],
                            onClick: () => {
                              activeEnd.value = 'start'
                              if (draftStart.value) {
                                viewYear.value = draftStart.value.getFullYear()
                                viewMonth.value = draftStart.value.getMonth()
                              }
                            }
                          },
                          [h('small', null, '开始'), h('span', null, draftStart.value ? formatDateTime(draftStart.value.getTime()) : '未选择')]
                        ),
                        h(
                          'button',
                          {
                            type: 'button',
                            class: ['ui-picker-range-tab', activeEnd.value === 'end' && 'is-active'],
                            onClick: () => {
                              activeEnd.value = 'end'
                              if (draftEnd.value) {
                                viewYear.value = draftEnd.value.getFullYear()
                                viewMonth.value = draftEnd.value.getMonth()
                              }
                            }
                          },
                          [h('small', null, '结束'), h('span', null, draftEnd.value ? formatDateTime(draftEnd.value.getTime()) : '未选择')]
                        )
                      ]),
                      renderCalendar({
                        viewYear: viewYear.value,
                        viewMonth: viewMonth.value,
                        onPrev: () => shiftMonth(-1),
                        onNext: () => shiftMonth(1),
                        selectedDate: activeDate,
                        rangeStart: draftStart.value,
                        rangeEnd: draftEnd.value,
                        isDisabled: props.disableFuture ? d => startOfDayMs(d) > startOfDayMs(new Date()) : null,
                        onSelect: setActiveDate
                      }),
                      renderTimeRow(
                        curHour,
                        curMin,
                        hh => setTimePart(hh, curMin),
                        mm => setTimePart(curHour, mm)
                      ),
                      h('div', { class: 'ui-picker-footer' }, [
                        h('div', { class: 'ui-picker-shortcuts' }, [
                          h('button', { type: 'button', class: 'ui-picker-link', onClick: () => applyShortcut(3600 * 1000) }, '1小时'),
                          h('button', { type: 'button', class: 'ui-picker-link', onClick: () => applyShortcut(24 * 3600 * 1000) }, '24小时'),
                          h('button', { type: 'button', class: 'ui-picker-link', onClick: () => applyShortcut(7 * 24 * 3600 * 1000) }, '7天')
                        ]),
                        h(
                          'button',
                          {
                            type: 'button',
                            class: 'ui-picker-confirm',
                            onClick: () => commit(draftStart.value, draftEnd.value)
                          },
                          '确定'
                        )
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

export const UiDateTime = defineComponent({
  name: 'UiDateTime',
  inheritAttrs: false,
  props: { modelValue: Number, clearable: Boolean, disabled: Boolean, disablePast: Boolean, disableFuture: Boolean, placeholder: String },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, emit }) {
    const open = ref(false)
    const draft = ref(null)
    const nowInit = new Date()
    const viewYear = ref(nowInit.getFullYear())
    const viewMonth = ref(nowInit.getMonth())

    const syncFromModel = () => {
      const d = props.modelValue != null ? new Date(Number(props.modelValue)) : null
      draft.value = d && !Number.isNaN(d.getTime()) ? d : null
      const anchor = draft.value || new Date()
      viewYear.value = anchor.getFullYear()
      viewMonth.value = anchor.getMonth()
    }

    watch(open, v => {
      if (v) syncFromModel()
    })

    const shiftMonth = delta => {
      const d = new Date(viewYear.value, viewMonth.value + delta, 1)
      viewYear.value = d.getFullYear()
      viewMonth.value = d.getMonth()
    }

    const commit = d => {
      const ms = d ? d.getTime() : null
      emit('update:modelValue', ms)
      emit('change', ms)
      open.value = false
    }

    const clear = e => {
      e.stopPropagation()
      emit('update:modelValue', null)
      emit('change', null)
    }

    return () => {
      const hasVal = props.modelValue != null && !Number.isNaN(Number(props.modelValue))
      const curHour = draft.value ? draft.value.getHours() : new Date().getHours()
      const curMin = draft.value ? draft.value.getMinutes() : new Date().getMinutes()
      const todayMs = startOfDayMs(new Date())

      return h(
        PopoverRoot,
        {
          open: open.value && !props.disabled,
          'onUpdate:open': v => {
            if (!props.disabled) open.value = v
          }
        },
        {
          default: () => [
            h(
              PopoverTrigger,
              { asChild: true },
              {
                default: () =>
                  h(
                    'div',
                    {
                      ...attrs,
                      role: 'button',
                      tabindex: props.disabled ? -1 : 0,
                      'aria-label': attrs['aria-label'] || props.placeholder || '选择日期时间',
                      class: [
                        'ui-date-time',
                        'ui-picker-box',
                        open.value && 'is-open',
                        props.disabled && 'is-disabled',
                        attrs.class
                      ]
                    },
                    [
                      h(Calendar, { class: 'ui-picker-box__icon', 'aria-hidden': 'true' }),
                      h(
                        'span',
                        { class: ['ui-picker-box__text', !hasVal && 'is-placeholder'] },
                        hasVal ? formatDateTime(props.modelValue) : props.placeholder || '选择日期时间'
                      ),
                      props.clearable && hasVal && !props.disabled
                        ? h('button', { type: 'button', class: 'ui-input__action', 'aria-label': '清空日期时间', onClick: clear }, [h(X)])
                        : null
                    ]
                  )
              }
            ),
            h(PopoverPortal, null, {
              default: () =>
                h(
                  PopoverContent,
                  { class: 'ui-picker-popover', sideOffset: 6, align: 'start' },
                  {
                    default: () => [
                      renderCalendar({
                        viewYear: viewYear.value,
                        viewMonth: viewMonth.value,
                        onPrev: () => shiftMonth(-1),
                        onNext: () => shiftMonth(1),
                        selectedDate: draft.value,
                        isDisabled: d => {
                          const ms = startOfDayMs(d)
                          if (props.disablePast && ms < todayMs) return true
                          if (props.disableFuture && ms > todayMs) return true
                          return false
                        },
                        onSelect: d => {
                          draft.value = new Date(d.getFullYear(), d.getMonth(), d.getDate(), curHour, curMin, 0, 0)
                        }
                      }),
                      renderTimeRow(
                        curHour,
                        curMin,
                        hh => {
                          const base = draft.value || new Date()
                          draft.value = new Date(base.getFullYear(), base.getMonth(), base.getDate(), hh, curMin, 0, 0)
                        },
                        mm => {
                          const base = draft.value || new Date()
                          draft.value = new Date(base.getFullYear(), base.getMonth(), base.getDate(), curHour, mm, 0, 0)
                        }
                      ),
                      h('div', { class: 'ui-picker-footer' }, [
                        h(
                          'button',
                          {
                            type: 'button',
                            class: 'ui-picker-link',
                            onClick: () => commit(new Date())
                          },
                          '此刻'
                        ),
                        h(
                          'button',
                          {
                            type: 'button',
                            class: 'ui-picker-confirm',
                            onClick: () => commit(draft.value || new Date())
                          },
                          '确定'
                        )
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

export const UiMonth = defineComponent({
  name: 'UiMonth',
  inheritAttrs: false,
  props: { modelValue: String, clearable: Boolean, disabled: Boolean, placeholder: String },
  emits: ['update:modelValue', 'change'],
  setup(props, { attrs, emit }) {
    const open = ref(false)
    const viewYear = ref(new Date().getFullYear())
    watch(open, v => {
      if (v) {
        const m = String(props.modelValue || '').match(/^(\d{4})-(\d{2})$/)
        viewYear.value = m ? Number(m[1]) : new Date().getFullYear()
      }
    })
    const clear = e => {
      e.stopPropagation()
      emit('update:modelValue', '')
      emit('change', '')
    }
    return () => {
      const hasVal = Boolean(props.modelValue)
      return h(
        PopoverRoot,
        {
          open: open.value && !props.disabled,
          'onUpdate:open': v => {
            if (!props.disabled) open.value = v
          }
        },
        {
          default: () => [
            h(
              PopoverTrigger,
              { asChild: true },
              {
                default: () =>
                  h(
                    'div',
                    {
                      ...attrs,
                      role: 'button',
                      tabindex: props.disabled ? -1 : 0,
                      'aria-label': attrs['aria-label'] || props.placeholder || '选择月份',
                      class: [
                        'ui-month',
                        'ui-picker-box',
                        open.value && 'is-open',
                        props.disabled && 'is-disabled',
                        attrs.class
                      ]
                    },
                    [
                      h(Calendar, { class: 'ui-picker-box__icon', 'aria-hidden': 'true' }),
                      h('span', { class: ['ui-picker-box__text', !hasVal && 'is-placeholder'] }, hasVal ? props.modelValue : props.placeholder || '选择月份'),
                      props.clearable && hasVal && !props.disabled
                        ? h('button', { type: 'button', class: 'ui-input__action', 'aria-label': '清空月份', onClick: clear }, [h(X)])
                        : null
                    ]
                  )
              }
            ),
            h(PopoverPortal, null, {
              default: () =>
                h(
                  PopoverContent,
                  { class: 'ui-picker-popover ui-picker-popover--month', sideOffset: 6, align: 'start' },
                  {
                    default: () => [
                      h('div', { class: 'ui-cal__head' }, [
                        h('button', { type: 'button', class: 'ui-cal__nav', 'aria-label': '上一年', onClick: () => (viewYear.value -= 1) }, [h(ChevronLeft)]),
                        h('span', { class: 'ui-cal__title' }, `${viewYear.value} 年`),
                        h('button', { type: 'button', class: 'ui-cal__nav', 'aria-label': '下一年', onClick: () => (viewYear.value += 1) }, [h(ChevronRight)])
                      ]),
                      h(
                        'div',
                        { class: 'ui-month-grid' },
                        Array.from({ length: 12 }, (_, idx) => {
                          const val = `${viewYear.value}-${pad2(idx + 1)}`
                          return h(
                            'button',
                            {
                              key: val,
                              type: 'button',
                              class: ['ui-month-grid__item', props.modelValue === val && 'is-selected'],
                              onClick: () => {
                                emit('update:modelValue', val)
                                emit('change', val)
                                open.value = false
                              }
                            },
                            `${idx + 1} 月`
                          )
                        })
                      )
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
