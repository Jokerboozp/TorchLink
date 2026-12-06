import { reactive } from 'vue'
import { isAbort } from '../latest.js'

export interface PanelQueryState {
  data?: any
  loading: boolean
  error: string
}

export interface PanelQueryQueueOptions {
  maxParallel: number
  getPanels: () => any[]
  fetchPanelData: (panel: any, signal: AbortSignal) => Promise<any>
  formatError: (error: unknown) => string
}

// 面板数据请求队列：同一面板只保留最新请求，整体并发不超过 maxParallel。
export function usePanelQueryQueue(options: PanelQueryQueueOptions) {
  const panelState = reactive<Record<string, PanelQueryState>>({})
  const controllers = new Map<string | number, AbortController>()
  let queue: any[] = []
  let active = 0

  function cancelAll() {
    queue = []
    for (const c of controllers.values()) c.abort()
    controllers.clear()
    // Aborted requests still own their slots until their promises settle.
  }

  function clearState() {
    for (const key of Object.keys(panelState)) delete panelState[key]
  }

  function loadPanels() {
    cancelAll()
    for (const panel of options.getPanels()) {
      panelState[panel.id] = { ...(panelState[panel.id] || {}), loading: true, error: '' }
      queue.push(panel)
    }
    pump()
  }

  function pump() {
    while (active < options.maxParallel && queue.length) {
      const panel = queue.shift()
      active++
      fetchPanel(panel).finally(() => {
        active--
        pump()
      })
    }
  }

  async function fetchPanel(panel: any) {
    const controller = new AbortController()
    controllers.get(panel.id)?.abort()
    controllers.set(panel.id, controller)
    try {
      const data = await options.fetchPanelData(panel, controller.signal)
      if (controllers.get(panel.id) !== controller) return
      panelState[panel.id] = { data, loading: false, error: '' }
    } catch (e) {
      if (controllers.get(panel.id) !== controller || isAbort(e)) return
      panelState[panel.id] = { data: null, loading: false, error: options.formatError(e) }
    } finally {
      if (controllers.get(panel.id) === controller) controllers.delete(panel.id)
    }
  }

  return { panelState, loadPanels, cancelAll, clearState }
}
