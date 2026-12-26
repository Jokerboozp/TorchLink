import { alarmType } from './labels.js'
import { compactCount, count, ringSegments } from './dashboard.js'

const PREF_PREFIX = 'iot:wallboard-prefs:'
const DEFAULT_PREFS = Object.freeze({
  autoPopup: true,
  soundEnabled: true,
  autoCycle: false,
  blueprintMode: true
})

const LEVEL_PRIORITY = Object.freeze({ CRITICAL: 5, HIGH: 4, MEDIUM: 3, LOW: 2, INFO: 1 })
const DEVICE_STATE_META = Object.freeze([
  { key: 'ONLINE', name: '在线', color: 'var(--mint)' },
  { key: 'OFFLINE', name: '离线', color: 'var(--offline)' },
  { key: 'SUSPECTED_OFFLINE', name: '疑似离线', color: 'var(--amber)' },
  { key: 'NEVER_SEEN', name: '待连接', color: 'var(--blue)' },
  { key: 'UNKNOWN', name: '未知', color: '#64748b' }
])
const KNOWN_STATE_KEYS = new Set(DEVICE_STATE_META.map(item => item.key))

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

export function wallboardTrendModel(trend = []) {
  const items = Array.isArray(trend)
    ? trend.map(item => ({
        date: String(item?.date || ''),
        shortDate: String(item?.date || '')
          .slice(5)
          .replace('-', '/'),
        count: count(item?.count ?? item?.total ?? 0)
      }))
    : []
  const total = items.reduce((sum, item) => sum + item.count, 0)
  const avg = items.length ? total / items.length : 0
  const maxRaw = Math.max(0, ...items.map(item => item.count))
  // 图形和坐标标签共用百分比坐标，缩放时文字大小保持不变。
  const step = Math.max(1, Math.ceil(maxRaw / 4))
  const points = items.map((item, index) => ({
    ...item,
    index,
    x: items.length === 1 ? 50 : (index / (items.length - 1)) * 100,
    y: 100 - (item.count / (step * 4)) * 100
  }))
  const ticks = Array.from({ length: 5 }, (_, i) => ({ label: compactCount(step * i, 2), y: 100 - i * 25 }))
  const line = points.map(p => `${p.x.toFixed(2)},${p.y.toFixed(2)}`).join(' ')
  return {
    points,
    ticks,
    total,
    avg: Math.round(avg * 10) / 10,
    line,
    area: points.length > 1 ? `0,100 ${line} 100,100` : ''
  }
}

export function wallboardTopAlarmTypes(alarmTypeCounts = {}, limit = 4) {
  const merged = new Map()
  for (const [code, raw] of Object.entries(alarmTypeCounts || {})) {
    const n = count(raw)
    if (!n) continue
    const name = alarmType(code)
    merged.set(name, (merged.get(name) || 0) + n)
  }
  const rows = [...merged].sort(([a, n], [b, m]) => m - n || a.localeCompare(b))
  return rows.slice(0, limit).map(([name, n]) => ({ name, count: n, barPercent: (n / rows[0][1]) * 100 }))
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
