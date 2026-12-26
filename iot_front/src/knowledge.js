// 知识库页面共用的智能体、分类与索引状态判断。

export function agentKey(item) {
  return item?.id || item?.workflowId || ''
}
export function agentName(item) {
  return item?.name || item?.label || agentKey(item) || '未命名智能体'
}
export function agentLabel(agents, id) {
  if (!id) return '未关联智能体'
  const agent = (agents || []).find(item => agentKey(item) === id)
  return agent ? agentName(agent) : id
}
const categoryNames = {
  manual: '设备手册',
  'alarm-sop': '告警处置操作规程',
  maintenance: '运维维修',
  regulation: '消防规范',
  faq: '常见问题'
}
export function categoryLabel(value) {
  return categoryNames[value] || value || '未分类'
}
export function isIndexing(document) {
  return ['PENDING', 'UPLOADED', 'INDEXING', 'DELETING'].includes(document?.status)
}
// Old indexes can point repeated passages back to the beginning of the document.
export function needsChunkRefresh(document) {
  const meta = document?.metadata
  return (
    document?.status === 'INDEXED' &&
    meta?.chunking?.strategy === 'fixed-window-overlap' &&
    (meta.chunks > 1 || meta.characters > meta.chunking.size)
  )
}

export const retryable = document =>
  document?.status === 'INDEX_FAILED' ||
  (document?.status === 'UPLOADED' && Boolean(document.metadata?.indexRetryAt)) ||
  needsChunkRefresh(document)
