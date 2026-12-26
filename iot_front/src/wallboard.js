import { alarmLevels, alarmType, alarmTypes, inspectionSeverities, rootCauseCategories } from './labels.js'
import { compactCount, count, ringSegments } from './dashboard.js'

const PREF_PREFIX = 'iot:wallboard-prefs:'
const DEFAULT_PREFS = Object.freeze({
  autoPopup: true,
  soundEnabled: true,
  autoCycle: false,
  blueprintMode: true
})

const LEVEL_PRIORITY = Object.freeze({ CRITICAL: 5, HIGH: 4, MEDIUM: 3, LOW: 2, INFO: 1 })
const LEVEL_COLORS = Object.freeze({
  CRITICAL: '#ff4d5a',
  HIGH: '#fb923c',
  MEDIUM: '#fbbf24',
  LOW: '#38bdf8',
  INFO: '#64748b'
})
const DEVICE_STATE_META = Object.freeze([
  { key: 'ONLINE', name: '在线', color: '#10b981' },
  { key: 'SUSPECTED_OFFLINE', name: '疑似离线', color: '#f59e0b' },
  { key: 'OFFLINE', name: '离线', color: '#ef4444' },
  { key: 'NEVER_SEEN', name: '待连接', color: '#38bdf8' },
  { key: 'UNKNOWN', name: '未知', color: '#64748b' }
])
const KNOWN_STATE_KEYS = new Set(DEVICE_STATE_META.map(item => item.key))
const RISK_TONES = Object.freeze({ CRITICAL: 'critical', HIGH: 'danger', MEDIUM: 'warning', LOW: 'info' })

function upper(value) {
  return String(value ?? '')
    .trim()
    .toUpperCase()
}

export const isHighLevel = level => {
  const code = upper(level)
  return code === 'CRITICAL' || code === 'HIGH'
}

export const isActiveStatus = status => upper(status) === 'ACTIVE'

function rankRows(rows, limit, tieKey = 'key') {
  const sorted = rows.filter(item => item.count > 0).sort((a, b) => b.count - a.count || a[tieKey].localeCompare(b[tieKey]))
  const total = sorted.reduce((sum, item) => sum + item.count, 0)
  const max = sorted[0]?.count || 1
  return sorted.slice(0, limit).map(item => ({
    ...item,
    share: total > 0 ? (item.count / total) * 100 : 0,
    barPercent: Math.max(4, Math.round((item.count / max) * 100))
  }))
}

export function wallboardOnlineStats(dashboard) {
  const states = dashboard?.states || {}
  const total = count(dashboard?.devices ?? 0)
  const online = count(dashboard?.online ?? states.ONLINE ?? 0)
  const offline = count(states.OFFLINE)
  const rate = total > 0 ? Math.min(1, online / total) : null
  return {
    total,
    online,
    offline,
    onlineRateText: rate == null ? '—' : `${(rate * 100).toFixed(1)}%`,
    onlinePercent: rate == null ? 0 : Math.round(rate * 1000) / 10
  }
}

export function wallboardDeviceRings(states = {}) {
  const list = DEVICE_STATE_META.map(meta => ({ ...meta, count: count(states[meta.key]) })).filter(
    item => item.key !== 'UNKNOWN' || item.count > 0
  )
  const other = Object.entries(states)
    .filter(([k]) => !KNOWN_STATE_KEYS.has(k))
    .reduce((sum, [, v]) => sum + count(v), 0)
  if (other > 0) list.push({ key: 'OTHER', name: '其他', color: '#818cf8', count: other })
  return ringSegments(list)
}

export function wallboardLevelBreakdown(levels = {}) {
  const keys = ['CRITICAL', 'HIGH', 'MEDIUM', 'LOW', 'INFO']
  const total = Object.values(levels).reduce((sum, v) => sum + count(v), 0)
  return keys.map(key => {
    const n = count(levels[key])
    return {
      key,
      name: alarmLevels[key] || key,
      count: n,
      color: LEVEL_COLORS[key] || '#64748b',
      percent: total > 0 ? (n / total) * 100 : 0
    }
  })
}

export function wallboardTrendModel(trend = []) {
  const items = Array.isArray(trend)
    ? trend.map(item => ({
        date: String(item?.date || ''),
        shortDate: String(item?.date || '').slice(5).replace('-', '/'),
        count: count(item?.count ?? item?.total ?? 0)
      }))
    : []
  const total = items.reduce((sum, item) => sum + item.count, 0)
  const avg = items.length ? total / items.length : 0
  const maxRaw = Math.max(0, ...items.map(item => item.count))
  const peak = items.reduce((best, item) => (!best || item.count > best.count ? item : best), null)

  const ceilingBase = Math.max(4, maxRaw)
  const mag = 10 ** Math.floor(Math.log10(ceilingBase))
  const top = Math.max(4, Math.ceil(ceilingBase / mag) * mag)
  const step = top / 4

  const padLeft = 36
  const padRight = 14
  const padTop = 16
  const width = 420
  const height = 156
  const plotW = width - padLeft - padRight
  const plotH = height - padTop - 26
  const bottomY = padTop + plotH

  const points = items.map((item, index) => {
    const x = items.length === 1 ? padLeft + plotW / 2 : padLeft + (index * plotW) / (items.length - 1)
    const y = bottomY - (item.count / top) * plotH
    return { ...item, index, x, y, barHeight: Math.max(0, bottomY - y) }
  })

  const ticks = Array.from({ length: 5 }, (_, i) => {
    const value = Math.round(step * i)
    return { value, label: compactCount(value, 1), y: bottomY - (i / 4) * plotH }
  })

  const avgY = bottomY - (Math.min(avg, top) / top) * plotH
  const line = points.map(p => `${p.x.toFixed(1)},${p.y.toFixed(1)}`).join(' ')
  const area = points.length > 1 ? `${points[0].x.toFixed(1)},${bottomY} ${line} ${points.at(-1).x.toFixed(1)},${bottomY}` : ''

  return {
    width,
    height,
    padLeft,
    padRight,
    padTop,
    bottomY,
    plotW,
    plotH,
    barWidth: items.length > 16 ? 5 : 10,
    points,
    ticks,
    total,
    avg: Math.round(avg * 10) / 10,
    avgY,
    peak: peak && peak.count > 0 ? peak : null,
    line,
    area
  }
}

export function wallboardTopAlarmTypes(alarmTypeCounts = {}, limit = 6) {
  const merged = new Map()
  for (const [code, raw] of Object.entries(alarmTypeCounts || {})) {
    const n = count(raw)
    if (!n) continue
    const name = alarmTypes[code] || alarmType(code)
    merged.set(name, (merged.get(name) || 0) + n)
  }
  return rankRows(
    [...merged.entries()].map(([name, n]) => ({ key: name, name, count: n })),
    limit,
    'name'
  )
}

export function wallboardRootCauseRows(rootCauseCounts = {}, limit = 6) {
  return rankRows(
    Object.entries(rootCauseCounts || {}).map(([code, raw]) => ({
      code,
      label: rootCauseCategories[code] || code,
      count: count(raw)
    })),
    limit,
    'code'
  )
}

export function wallboardProductRows(products = [], limit = 6) {
  const rows = (Array.isArray(products) ? products : []).map(item => ({
    key: String(item?.key || item?.name || ''),
    name: String(item?.name || item?.key || '未命名模板'),
    count: count(item?.count)
  }))
  return rankRows(rows, limit, 'key')
}

export function normalizeRiskBadge(value, kind = 'inspection') {
  const code = upper(value)
  const map = kind === 'alarm' ? alarmLevels : inspectionSeverities
  return {
    code,
    label: map[code] || alarmLevels[code] || inspectionSeverities[code] || code || '未分级',
    tone: RISK_TONES[code] || 'neutral'
  }
}

export function sortWallboardAlarms(alarms = []) {
  return [...alarms].sort((a, b) => {
    const activeDiff = Number(isActiveStatus(b?.status)) - Number(isActiveStatus(a?.status))
    if (activeDiff) return activeDiff
    const prioDiff = (LEVEL_PRIORITY[upper(b?.alarmLevel)] || 0) - (LEVEL_PRIORITY[upper(a?.alarmLevel)] || 0)
    if (prioDiff) return prioDiff
    return Number(b?.lastTriggeredAt || b?.firstTriggeredAt || 0) - Number(a?.lastTriggeredAt || a?.firstTriggeredAt || 0)
  })
}

export function reconcileWallboardAlarms(prevAlarms = [], activeSettled = null, ackedSettled = null) {
  const prev = Array.isArray(prevAlarms) ? prevAlarms : []
  const activeOk = activeSettled?.status === 'fulfilled' && activeSettled.value != null
  const ackedOk = ackedSettled?.status === 'fulfilled' && ackedSettled.value != null

  const freshBuckets = []
  const fallbackBuckets = []
  if (activeOk) {
    freshBuckets.push(Array.isArray(activeSettled.value.items) ? activeSettled.value.items : [])
  } else {
    fallbackBuckets.push(prev.filter(a => isActiveStatus(a?.status)))
  }
  if (ackedOk) {
    freshBuckets.push(Array.isArray(ackedSettled.value.items) ? ackedSettled.value.items : [])
  } else {
    fallbackBuckets.push(prev.filter(a => !isActiveStatus(a?.status)))
  }

  const byId = new Map()
  for (const list of [...freshBuckets, ...fallbackBuckets]) {
    for (const item of list) {
      if (item?.alarmId && !byId.has(item.alarmId)) byId.set(item.alarmId, item)
    }
  }

  return {
    alarms: sortWallboardAlarms([...byId.values()]),
    activeOk,
    ackedOk,
    activeTotal: activeOk ? count(activeSettled.value.total ?? activeSettled.value.items?.length ?? 0) : null,
    ackedTotal: ackedOk ? count(ackedSettled.value.total ?? ackedSettled.value.items?.length ?? 0) : null,
    error: !activeOk ? activeSettled?.reason || null : !ackedOk ? ackedSettled?.reason || null : null
  }
}

export function alarmHeadline(alarm) {
  if (!alarm) return '—'
  const text = String(alarm.content || alarm.details?.description || alarm.details?.reason || '').trim()
  return text || alarmType(alarm.alarmType)
}

export function alarmLocationText(alarm) {
  const loc = alarm?.location
  if (!loc) return alarm?.componentLocation || ''
  return [loc.unitName, loc.buildingName, loc.floorName, loc.pointName].filter(Boolean).join(' / ')
}

export function formatElapsedMs(ms) {
  const totalSec = Math.max(0, Math.floor(Number(ms || 0) / 1000))
  const days = Math.floor(totalSec / 86400)
  const hours = Math.floor((totalSec % 86400) / 3600)
  const mins = Math.floor((totalSec % 3600) / 60)
  const secs = totalSec % 60
  const pad = n => String(n).padStart(2, '0')
  if (days > 0) return `${days}天 ${pad(hours)}:${pad(mins)}`
  if (hours > 0) return `${pad(hours)}:${pad(mins)}:${pad(secs)}`
  return `${pad(mins)}:${pad(secs)}`
}

export function formatSlaDuration(ms) {
  const n = Number(ms || 0)
  if (!Number.isFinite(n) || n <= 0) return '—'
  const secs = n / 1000
  if (secs < 60) return `${Math.round(secs)} 秒`
  if (secs < 3600) return `${(secs / 60).toFixed(1)} 分钟`
  return `${(secs / 3600).toFixed(1)} 小时`
}

export function alarmElapsedMs(alarm, nowMs = Date.now()) {
  const anchor = Number(alarm?.firstTriggeredAt || alarm?.lastTriggeredAt || 0)
  return anchor && nowMs > anchor ? nowMs - anchor : 0
}

export function isSlaBreached(alarm, nowMs = Date.now(), thresholdMs = 180000) {
  return Boolean(alarm && isActiveStatus(alarm.status) && alarmElapsedMs(alarm, nowMs) >= thresholdMs)
}

function prefKey(identity = {}) {
  return `${PREF_PREFIX}${encodeURIComponent(String(identity.tenant || 'default'))}:${encodeURIComponent(String(identity.user || 'default'))}`
}

function normalizePrefs(raw) {
  return {
    autoPopup: raw?.autoPopup !== false,
    soundEnabled: raw?.soundEnabled !== false,
    autoCycle: Boolean(raw?.autoCycle),
    blueprintMode: raw?.blueprintMode !== false
  }
}

function resolveStorage(storage) {
  return storage || (typeof localStorage !== 'undefined' ? localStorage : null)
}

export function loadWallboardPrefs(storage, identity) {
  const target = resolveStorage(storage)
  if (!target) return { ...DEFAULT_PREFS }
  try {
    return normalizePrefs(JSON.parse(target.getItem(prefKey(identity)) || '{}'))
  } catch {
    return { ...DEFAULT_PREFS }
  }
}

export function saveWallboardPrefs(storage, identity, prefs) {
  const normalized = normalizePrefs(prefs)
  const target = resolveStorage(storage)
  if (target) {
    try {
      target.setItem(prefKey(identity), JSON.stringify(normalized))
    } catch {
      /* 隐私模式或存储配额满时仅保留当前会话生效 */
    }
  }
  return normalized
}
