import { UiMessage } from './ui/feedback'

// 复制文本到剪贴板；浏览器拒绝时退回选中隐藏文本框复制。返回是否成功。
export async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    if (typeof document === 'undefined') return false
    const area = document.createElement('textarea')
    area.value = text
    document.body.appendChild(area)
    area.select()
    const ok = document.execCommand('copy')
    area.remove()
    return ok
  }
}

export async function copyWithFeedback(text, successMessage = '已复制', failMessage = '复制失败，请手动复制') {
  const ok = await copyText(String(text ?? ''))
  if (ok) UiMessage.success(successMessage)
  else UiMessage.warning(failMessage)
  return ok
}
