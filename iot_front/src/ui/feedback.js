import { defineComponent, h, reactive, ref } from 'vue'
import { DialogContent, DialogOverlay, DialogPortal, DialogRoot, DialogTitle } from 'reka-ui'
import { AlertTriangle, CheckCircle2, Info, X, XCircle } from '@lucide/vue'

// 全局轻量消息队列与确认框，供业务代码和异步回调随时调用，不依赖重型 UI 库。
let nextToastId = 1
const toasts = reactive([])
const confirmState = ref(null)

function pushToast(type, content) {
  const text = String(content ?? '')
  if (!text) return
  const id = nextToastId++
  toasts.push({ id, type, text })
  while (toasts.length > 5) toasts.shift()
  if (typeof window !== 'undefined') {
    window.setTimeout(() => removeToast(id), type === 'error' ? 4500 : 3200)
  }
}

function removeToast(id) {
  const idx = toasts.findIndex(item => item.id === id)
  if (idx >= 0) toasts.splice(idx, 1)
}

export const UiMessage = {
  success: content => pushToast('success', content),
  info: content => pushToast('info', content),
  warning: content => pushToast('warning', content),
  error: content => pushToast('error', content)
}

export const UiMessageBox = {
  confirm(content, title = '请确认', options = {}) {
    return new Promise((resolve, reject) => {
      let settled = false
      const finish = (ok, value) => {
        if (settled) return
        settled = true
        confirmState.value = null
        if (ok) resolve(value)
        else reject(value)
      }
      confirmState.value = {
        title: title || '请确认',
        content: String(content ?? ''),
        type: options.type || 'warning',
        confirmText: options.confirmButtonText || '确定',
        cancelText: options.cancelButtonText || '取消',
        confirm: () => finish(true, 'confirm'),
        cancel: reason => finish(false, reason || 'cancel')
      }
    })
  }
}

const toastIcons = {
  success: CheckCircle2,
  info: Info,
  warning: AlertTriangle,
  error: XCircle
}

export const UiFeedbackHost = defineComponent({
  name: 'UiFeedbackHost',
  setup() {
    return () => [
      toasts.length
        ? h(
            'div',
            { class: 'ui-toast-stack', role: 'region', 'aria-live': 'polite', 'aria-label': '系统消息' },
            toasts.map(item => {
              const Icon = toastIcons[item.type] || Info
              return h('div', { key: item.id, class: ['ui-toast', `ui-toast--${item.type}`] }, [
                h(Icon, { class: 'ui-toast__icon', 'aria-hidden': 'true' }),
                h('span', { class: 'ui-toast__text' }, item.text),
                h(
                  'button',
                  { type: 'button', class: 'ui-toast__close', 'aria-label': '关闭', onClick: () => removeToast(item.id) },
                  [h(X)]
                )
              ])
            })
          )
        : null,
      h(
        DialogRoot,
        {
          open: Boolean(confirmState.value),
          'onUpdate:open': open => {
            if (!open) confirmState.value?.cancel('close')
          }
        },
        {
          default: () =>
            confirmState.value
              ? h(DialogPortal, null, {
                  default: () => [
                    h(DialogOverlay, { class: 'ui-overlay' }),
                    h(
                      DialogContent,
                      {
                        class: 'ui-confirm-dialog',
                        onEscapeKeyDown: () => confirmState.value?.cancel('close'),
                        onPointerDownOutside: () => confirmState.value?.cancel('close')
                      },
                      {
                        default: () => {
                          const state = confirmState.value
                          if (!state) return null
                          return [
                            h('div', { class: 'ui-confirm-dialog__head' }, [
                              h(AlertTriangle, { class: 'ui-confirm-dialog__icon', 'aria-hidden': 'true' }),
                              h(DialogTitle, { class: 'ui-confirm-dialog__title' }, { default: () => state.title })
                            ]),
                            h('p', { class: 'ui-confirm-dialog__body' }, state.content),
                            h('div', { class: 'ui-confirm-dialog__actions' }, [
                              h(
                                'button',
                                {
                                  type: 'button',
                                  class: 'ui-button ui-button--default ui-button--medium',
                                  onClick: () => state.cancel('cancel')
                                },
                                [h('span', { class: 'ui-button__content' }, state.cancelText)]
                              ),
                              h(
                                'button',
                                {
                                  type: 'button',
                                  class: `ui-button ui-button--${state.type === 'error' || state.type === 'danger' ? 'error' : 'primary'} ui-button--medium`,
                                  onClick: () => state.confirm()
                                },
                                [h('span', { class: 'ui-button__content' }, state.confirmText)]
                              )
                            ])
                          ]
                        }
                      }
                    )
                  ]
                })
              : null
        }
      )
    ]
  }
})
