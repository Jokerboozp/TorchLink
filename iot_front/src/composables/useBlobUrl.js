import { onBeforeUnmount, ref } from 'vue'
import { apiBlob, isAbort } from '../api'
import { useListLoader } from './useListLoader'

/**
 * 统一管理通过鉴权接口拉取的 Blob ObjectURL（例如楼层平面图）：
 * 自动取消并发中的旧请求、按 key 跳过重复下载，并在卸载时释放 ObjectURL。
 */
export function useBlobUrl(loadingRef = ref(false)) {
  const url = ref('')
  const loader = useListLoader(loadingRef)
  let currentKey = ''

  function release() {
    loader.cancel()
    if (url.value) URL.revokeObjectURL(url.value)
    url.value = ''
    currentKey = ''
  }

  async function load(path, key = path) {
    if (key && key === currentKey && url.value) return true
    release()
    if (!path) return false
    currentKey = key
    try {
      const blob = await loader.run(signal => apiBlob(path, { signal }))
      url.value = URL.createObjectURL(blob)
      return true
    } catch (err) {
      currentKey = ''
      if (isAbort(err)) return false
      throw err
    }
  }

  onBeforeUnmount(release)
  return { url, loading: loadingRef, load, release }
}
