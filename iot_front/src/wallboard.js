import { alarmLevels, alarmType, alarmTypes, inspectionSeverities, rootCauseCategories } from './labels.js'
import { compactCount, count, ringSegments } from './dashboard.js'

const PREF_PREFIX = 'iot:wallboard-prefs:'
export const DEFAULT_WALLBOARD_PREFS = Object.freeze({
  autoPopup: true,
  soundEnabled: true,
  autoCycle: false,
  blueprintMode: true
})

export const LEVEL_PRIORITY = Object.freeze({
  CRITICAL: 5,
  HIGH: 4,
  MEDIUM: 3,
  LOW: 2,
  INFO: 1
})

export const LEVEL_COLORS = Object.freeze({
  CRITICAL: '#ff4d5a',
  HIGH: '#fb923c',
  MEDIUM: '#fbbf24',
  LOW: '#38bdf8',
  INFO: '#64748b'
})

export const DEVICE_STATE_META = Object.freeze([
  { key: 'ONLINE', name: '在线', color: '#10b981' },
  { key: 'SUSPECTED_OFFLINE', name: '疑似离线', color: '#f59e0b' },
  { key: 'OFFLINE', name: '离线', color: '#ef4444' },
  { key: 'NEVER_SEEN', name: '待连接', color: '#38bdf8' },
  { key: 'UNKNOWN', name: '未知', color: '#64748b' }
])

function upper(value) {
  return String(value ?? '')
    .trim()
    .toUpperCase()
}

export function wallboardOnlineStats(dashboard) {
  const states = dashboard?.states || {}
  const total = count(dashboard?.devices ?? dashboard?.summary?.totalDevices ?? 0)
  const online = count(
    dashboard?.online ??
      (states.ONLINE != null ? count(states.ONLINE) + count(states.ALARM) : count(dashboard?.summary?.onlineDevices) + count(dashboard?.summary?.alarmDevices))
  )
  const offline = count(states.OFFLINE)
  const suspected = count(states.SUSPECTED_OFFLINE)
  const neverSeen = count(states.NEVER_SEEN)
  const rate = total > 0 ? Math.min(1, online / total) : null
  return {
    total,
    online,
    offline,
    suspected,
    neverSeen,
    onlineRate: rate,
    onlineRateText: rate == null ? '—' : `${(rate * 100).toFixed(1)}%`,
    onlinePercent: rate == null ? 0 : Math.round(rate * 1000) / 10
  }
}

export function wallboardDeviceRings(states = {}) {
  const knownKeys = new Set(DEVICE_STATE_META.map(item => item.key))
  const list = DEVICE_STATE_META.map(meta => ({
    ...meta,
    count: count(states[meta.key])
  })).filter(item => item.key !== 'UNKNOWN' || item.count > 0)
  const other = Object.entries(states)
    .filter(([k]) => !knownKeys.has(k))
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
  const padBottom = 26
  const width = 420
  const height = 156
  const plotW = width - padLeft - padRight
  const plotH = height - padTop - padBottom
  const bottomY = padTop + plotH

  const points = items.map((item, idx) => {
    const x = items.length === 1 ? padLeft + plotW / 2 : padLeft + (idx * plotW) / (items.length - 1)
    const y = bottomY - (item.count / top) * plotH
    return { ...item, index: idx, x, y, barHeight: Math.max(0, bottomY - y) }
  })

  const ticks = Array.from({ length: 5 }, (_, i) => {
    const value = Math.round(step * i)
    return {
      value,
      label: compactCount(value, 1),
      y: bottomY - (i / 4) * plotH
    }
  })

  const avgY = bottomY - (Math.min(avg, top) / top) * plotH
  const line = points.map(p => `${p.x.toFixed(1)},${p.y.toFixed(1)}`).join(' ')
  const area =
    points.length > 1
      ? `${points[0].x.toFixed(1)},${bottomY} ${line} ${points.at(-1).x.toFixed(1)},${bottomY}`
      : ''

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
    items,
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
  const sorted = [...merged.entries()]
    .map(([name, value]) => ({ key: name, name, count: value }))
    .sort((a, b) => b.count - a.count || a.name.localeCompare(b.name))
  const total = sorted.reduce((sum, item) => sum + item.count, 0)
  const max = sorted[0]?.count || 1
  return sorted.slice(0, limit).map(item => ({
    ...item,
    share: total > 0 ? (item.count / total) * 100 : 0,
    barPercent: Math.max(4, Math.round((item.count / max) * 100))
  }))
}

export function wallboardRootCauseRows(rootCauseCounts = {}, limit = 6) {
  const sorted = Object.entries(rootCauseCounts || {})
    .map(([code, raw]) => ({
      code,
      label: rootCauseCategories[code] || code,
      count: count(raw)
    }))
    .filter(item => item.count > 0)
    .sort((a, b) => b.count - a.count || a.code.localeCompare(b.code))
  const total = sorted.reduce((sum, item) => sum + item.count, 0)
  const max = sorted[0]?.count || 1
  return sorted.slice(0, limit).map(item => ({
    ...item,
    share: total > 0 ? (item.count / total) * 100 : 0,
    barPercent: Math.max(4, Math.round((item.count / max) * 100))
  }))
}

export function wallboardProductRows(products = [], limit = 6) {
  const sorted = (Array.isArray(products) ? products : [])
    .map(item => ({
      key: String(item?.key || item?.name || ''),
      name: String(item?.name || item?.key || '未命名模板'),
      count: count(item?.count)
    }))
    .filter(item => item.count > 0)
    .sort((a, b) => b.count - a.count || a.key.localeCompare(b.key))
  const total = sorted.reduce((sum, item) => sum + item.count, 0)
  const max = sorted[0]?.count || 1
  return sorted.slice(0, limit).map(item => ({
    ...item,
    share: total > 0 ? (item.count / total) * 100 : 0,
    barPercent: Math.max(4, Math.round((item.count / max) * 100))
  }))
}

export function normalizeRiskBadge(value, kind = 'inspection') {
  const code = upper(value)
  const map = kind === 'alarm' ? alarmLevels : inspectionSeverities
  const tone =
    code === 'CRITICAL'
      ? 'critical'
      : code === 'HIGH'
        ? 'danger'
        : code === 'MEDIUM'
          ? 'warning'
          : code === 'LOW'
            ? 'info'
            : 'neutral'
  return {
    code,
    label: map[code] || alarmLevels[code] || inspectionSeverities[code] || (code || '未分级'),
    tone
  }
}

export function sortWallboardAlarms(alarms = []) {
  return [...alarms].sort((a, b) => {
    const aActive = upper(a?.status) === 'ACTIVE' ? 1 : 0
    const bActive = upper(b?.status) === 'ACTIVE' ? 1 : 0
    if (aActive !== bActive) return bActive - aActive
    const aPrio = LEVEL_PRIORITY[upper(a?.alarmLevel)] || 0
    const bPrio = LEVEL_PRIORITY[upper(b?.alarmLevel)] || 0
    if (aPrio !== bPrio) return bPrio - aPrio
    return Number(b?.lastTriggeredAt || b?.firstTriggeredAt || 0) - Number(a?.lastTriggeredAt || a?.firstTriggeredAt || 0)
  })
}

export function alarmHeadline(alarm) {
  if (!alarm) return '—'
  const text = String(alarm.content || alarm.details?.description || alarm.details?.reason || '').trim()
  if (text) return text
  return alarmType(alarm.alarmType)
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
  if (!anchor || nowMs <= anchor) return 0
  return nowMs - anchor
}

export function isSlaBreached(alarm, nowMs = Date.now(), thresholdMs = 180000) {
  if (!alarm || upper(alarm.status) !== 'ACTIVE') return false
  return alarmElapsedMs(alarm, nowMs) >= thresholdMs
}

function prefKey(identity = {}) {
  const tenant = encodeURIComponent(String(identity.tenant || 'default'))
  const user = encodeURIComponent(String(identity.user || 'default'))
  return `${PREF_PREFIX}${tenant}:${user}`
}

export function loadWallboardPrefs(storage, identity) {
  const target = storage || (typeof localStorage !== 'undefined' ? localStorage : null)
  if (!target) return { ...DEFAULT_WALLBOARD_PREFS }
  try {
    const raw = JSON.parse(target.getItem(prefKey(identity)) || '{}')
    return {
      autoPopup: raw.autoPopup !== false,
      soundEnabled: raw.soundEnabled !== false,
      autoCycle: Boolean(raw.autoCycle),
      blueprintMode: raw.blueprintMode !== false
    }
  } catch {
    return { ...DEFAULT_WALLBOARD_PREFS }
  }
}

export function saveWallboardPrefs(storage, identity, prefs) {
  const normalized = {
    autoPopup: prefs?.autoPopup !== false,
    soundEnabled: prefs?.soundEnabled !== false,
    autoCycle: Boolean(prefs?.autoCycle),
    blueprintMode: prefs?.blueprintMode !== false
  }
  const target = storage || (typeof localStorage !== 'undefined' ? localStorage : null)
  if (target) {
    try {
      target.setItem(prefKey(identity), JSON.stringify(normalized))
    } catch {
      /* Ignore quota or private-mode storage errors. */
    }
  }
  return normalized
}
