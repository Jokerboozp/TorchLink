import { ref } from 'vue'
import { api, isAbort, notifyError } from '../api'
import { useListLoader } from './useListLoader'

// 关联设备按关键字向服务端检索（最多 50 条），不预先加载全部设备：设备量大时
// 整表拉取会让页面长时间停在加载中。selected 返回当前已选设备编号（或 { id, name }），
// 它不在检索结果中时仍保留为选项并尽量保留已知名称，避免只显示编号或被清空。
export function useDeviceSearch(selected, options = {}) {
  const role = options.role || ''
  const devices = ref([])
  const loading = ref(false)
  const loader = useListLoader(loading)
  let timer = 0
  async function search(keyword = '') {
    try {
      const query = new URLSearchParams({ page: '1', pageSize: '50' })
      if (role) query.set('role', role)
      const q = String(keyword || '').trim()
      if (q) query.set('q', q)
      const data = await loader.run(signal => api(`/api/v1/device-registry?${query}`, { signal }))
      const found = (data.items || [])
        .map(item => item.device || item)
        .filter(item => item.id && (!role || (item.deviceRole || 'DIRECT') === role))
      const current = selected()
      const id = typeof current === 'string' ? current : current?.id || ''
      const preferredName = typeof current === 'object' && current ? current.name || '' : ''
      if (id && !found.some(item => item.id === id)) {
        const existing = devices.value.find(item => item.id === id)
        const knownName = existing?.name && existing.name !== id ? existing.name : ''
        found.unshift({ id, name: knownName || preferredName || existing?.name || id })
      }
      devices.value = found
    } catch (error) {
      if (!isAbort(error)) notifyError(error)
    }
  }
  // 输入停顿 300 毫秒后再检索。
  function onSearch(keyword) {
    clearTimeout(timer)
    timer = setTimeout(() => search(keyword), 300)
  }
  function dispose() {
    clearTimeout(timer)
    loader.cancel()
  }
  return { devices, loading, search, onSearch, dispose }
}
