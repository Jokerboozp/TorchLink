<script setup>
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { RouterView } from 'vue-router'
import {
  Bell,
  ChevronDown,
  ChevronRight,
  ClipboardCheck,
  KeyRound,
  LogOut,
  Menu,
  Moon,
  Network,
  PanelLeftClose,
  PanelLeftOpen,
  Search,
  Settings2,
  Sun,
  X
} from '@lucide/vue'
import { UiMessage } from './ui/feedback.js'
const GlobalAlertPopup = defineAsyncComponent(() => import('./components/GlobalAlertPopup.vue'))
const PasswordChangeDialog = defineAsyncComponent(() => import('./components/PasswordChangeDialog.vue'))
const TopbarWorkflowRuns = defineAsyncComponent(() => import('./components/TopbarWorkflowRuns.vue'))
import { resetAIConversation } from './aiConversation'
import { clearAIHistory } from './aiHistory'
import { clearHealthInspection } from './healthInspectionState'
import { api, download, notifyError, session } from './api'
import { linkablePages, router } from './router'
import { menuGroups, pages } from './router/navigation'
import { NAVIGATION_KEY, detailFromLocation, locationFor, pathOf } from './router/paths'
import { confirmDiscard, hasUnsaved } from './composables/unsavedGuard.js'
import { can, permissionState } from './permissions'
import { storeToRefs } from 'pinia'
import { onSessionReset, useSessionStore } from './stores/session'
import { isDark, setThemeMode } from './theme/mode.js'
import { realtimeStatus, retryRealtime, startRealtime, stopRealtime } from './realtime'
import { toRealtimeEvent } from './composables/useRealtime'
import { useMediaQuery } from './composables/useMediaQuery'

const sessionStore = useSessionStore()
const { authenticated, identity } = storeToRefs(sessionStore)
// 退出登录时由会话仓库统一清理：直播状态缓存与后台运行的智能助手对话。
const unbindAIReset = onSessionReset(resetAIConversation)
onBeforeUnmount(() => {
  unbindAIReset?.()
  cancelRestoreScroll?.()
})
const active = ref('dashboard')
const readStoredCollapse = () => {
  try {
    return localStorage.getItem('iot:sidebar-collapsed') === 'true'
  } catch {
    return false
  }
}
const collapsed = ref(readStoredCollapse())
watch(collapsed, value => {
  try {
    localStorage.setItem('iot:sidebar-collapsed', String(value))
  } catch {
    /* 浏览器禁用存储时只影响本次折叠状态。 */
  }
})
const narrow = useMediaQuery('(max-width: 767px)')
const navOpen = ref(false)
watch(narrow, value => {
  if (!value) navOpen.value = false
})
// 窄屏抽屉导航：打开时聚焦菜单搜索框，关闭时把焦点还给打开按钮，键盘与读屏用户不会丢失位置。
const menuSearch = ref(null)
const navToggle = ref(null)
watch(navOpen, async (open, wasOpen) => {
  if (!narrow.value || open === wasOpen) return
  await nextTick()
  if (open) menuSearch.value?.focus()
  else navToggle.value?.focus()
})
const contentArea = ref(null)
const pageKey = ref(0)
const loginLoading = ref(false)
const globalAlertPopup = ref(null)
// 登录不填写租户，由服务端使用部署配置的默认租户。
const loginForm = ref({ username: '', password: '' })
const currentUser = computed(() => identity.value.user || loginForm.value.username || '账户')
const displayUser = computed(() => (currentUser.value === 'admin' ? '管理员' : currentUser.value))
// 平台用户显示自己被分配的角色名称；登录凭据里的角色对所有平台用户都相同，不能用于显示。
const currentRole = computed(() =>
  identity.value.role === 'admin' ? '管理员' : identity.value.roleNames?.length ? identity.value.roleNames.join('、') : '平台用户'
)

const menuPerm = name => 'menu:' + (name === 'wallboard' ? 'dashboard' : name)
const current = computed(() => pages[active.value] || { title: '暂无可用功能' })
const currentGroup = computed(() => menuGroups.find(group => group.items.includes(active.value))?.label || '')
const hasActivePage = computed(() => Boolean(active.value && pages[active.value] && can(menuPerm(active.value))))
const immersiveWallboard = computed(() => active.value === 'wallboard' && hasActivePage.value)
const showHeader = computed(() => current.value.layout !== 'full' && current.value.header !== false && hasActivePage.value)
const navigable = name => can(menuPerm(name))
const visibleGroups = computed(() =>
  menuGroups.map(group => ({ ...group, items: group.items.filter(navigable) })).filter(group => group.items.length)
)
const firstAllowedPage = () => visibleGroups.value[0]?.items[0] || ''
// 侧栏菜单按名称或分组筛选；回车打开第一个匹配项。
const menuQuery = ref('')
const shownGroups = computed(() => {
  const query = menuQuery.value.trim().toLowerCase()
  if (!query) return visibleGroups.value
  return visibleGroups.value
    .map(group => ({
      ...group,
      items: group.label.toLowerCase().includes(query)
        ? group.items
        : group.items.filter(name => pages[name].title.toLowerCase().includes(query))
    }))
    .filter(group => group.items.length)
})
function openFirstMatch() {
  const name = shownGroups.value[0]?.items[0]
  if (!name) return
  menuQuery.value = ''
  openPage(name)
}

// 实时通道跟随权限：获得告警、设备等菜单时补连，全部失去时停止，避免授权后要重新登录才有告警提醒。
const realtimeAllowed = () => can(['menu:devices', 'menu:alarms', 'menu:dashboard', 'menu:raw', 'menu:floorplan'])
watch(realtimeAllowed, (allowed, before) => {
  if (!authenticated.value || allowed === before) return
  if (allowed) connect()
  else stopRealtime()
})

watch(
  () =>
    permissionState.accessVersion +
    '\n' +
    permissionState.items.join('\n') +
    '\n' +
    (sessionStore.enabledMenus ? sessionStore.enabledMenus.join(',') : '*'),
  (value, old) => {
    if (!authenticated.value || value === old) return
    // 智能助手的回答可在其他页面后台生成；授权变化后停止旧授权下的运行。
    resetAIConversation()
    if (!can(menuPerm(active.value))) {
      void router.replace(pathOf(firstAllowedPage() || 'dashboard'))
      return
    }
    // 仍可访问当前页面且有未保存修改时不重载页面，避免丢失填写内容；服务端仍按新权限校验每个请求。
    if (hasUnsaved()) {
      UiMessage.info('账户权限已更新，保存当前修改后重新打开页面即可按新权限显示')
      return
    }
    pageKey.value++
  }
)

// 回到窗口时同步权限；实时轮询已在后台更新权限，30 秒内的重复焦点不再请求。
let lastFocusSync = 0
function syncOnFocus() {
  if (Date.now() - lastFocusSync < 30000) return
  void syncIdentity()
}

async function syncIdentity() {
  if (!authenticated.value) return
  lastFocusSync = Date.now()
  try {
    await sessionStore.refresh()
    if (!routeApplied) applyRoute()
    else if (!can(menuPerm(active.value))) void router.replace(pathOf(firstAllowedPage() || 'dashboard'))
  } catch (error) {
    notifyError(error)
  }
}

// 地址栏与当前页面由 vue-router 同步：打开页面写入历史记录，前进后退和深链接按地址切换页面。
// 守卫按菜单权限放行，未知或无权限的地址改到首个可用页面；页面由下方 <RouterView> 渲染。
let routeApplied = false
// 权限就绪后按当前地址重新导航一次（登录前打开的深链接在登录后继续打开）。
function applyRoute() {
  routeApplied = true
  const { path, query, hash } = router.currentRoute.value
  void router.replace({ path, query, hash, force: true })
}
// openPage 发起的导航：携带的细节与是否已确认离开未保存页面；地址栏发起的导航（刷新、前进后退）从地址读取细节。
let pendingDetail
let navigationConfirmed = false
// 页面内容在 .app-content 内滚动，浏览器不会替它恢复位置：离开时按历史记录位置保存滚动高度，
// 前进后退回到该记录时恢复；其他导航回到顶部。页面重新挂载后数据异步加载，恢复时等内容足够高。
const scrollPositions = new Map()
let historyNavigation = false
const historyPosition = () => window.history.state?.position
// 由路由历史在处理 popstate 时同步通知，早于本次导航完成；直接监听 popstate 会晚于路由自己的处理。
router.options.history.listen((to, from, info) => {
  historyNavigation = info.type === 'pop'
})
let cancelRestoreScroll = null
function restoreScroll(top) {
  cancelRestoreScroll?.()
  // 重新挂载的页面加载数据时内容高度会变化：每 50 毫秒重新定位，位置连续保持 3 次即停止，最多 2 秒；
  // 用户在此期间自己滚动或按键则不再干预。
  let tries = 0,
    steady = 0,
    interrupted = false,
    timerId = null
  const area = contentArea.value
  const cleanup = () => {
    interrupted = true
    if (timerId !== null) {
      clearTimeout(timerId)
      timerId = null
    }
    area?.removeEventListener('wheel', cleanup)
    area?.removeEventListener('touchstart', cleanup)
    window.removeEventListener('keydown', cleanup)
    if (cancelRestoreScroll === cleanup) cancelRestoreScroll = null
  }
  cancelRestoreScroll = cleanup
  area?.addEventListener('wheel', cleanup, { once: true, passive: true })
  area?.addEventListener('touchstart', cleanup, { once: true, passive: true })
  window.addEventListener('keydown', cleanup, { once: true })
  const attempt = () => {
    timerId = null
    if (interrupted || !contentArea.value) return
    contentArea.value.scrollTo({ top })
    steady = Math.abs(contentArea.value.scrollTop - top) <= 1 ? steady + 1 : 0
    if (steady < 3 && ++tries < 40) timerId = setTimeout(attempt, 50)
    else cleanup()
  }
  timerId = setTimeout(attempt)
}
// 滚动时记下当前历史记录的位置；popstate 触发时历史记录已切换，不能再在导航时读取旧位置。
function rememberScroll() {
  const position = historyPosition()
  if (position !== undefined && contentArea.value) scrollPositions.set(position, contentArea.value.scrollTop)
}
router.beforeEach(async (to, from) => {
  if (!authenticated.value || !permissionState.ready) return true
  const page = to.meta.page
  if (!page || !can(menuPerm(page))) {
    const first = firstAllowedPage()
    return first ? { path: pathOf(first), replace: true } : true
  }
  // 前进后退离开有未保存修改的页面时先确认；取消则停留在当前地址。
  const confirmed = navigationConfirmed
  navigationConfirmed = false
  if (!confirmed && from.matched.length && hasUnsaved() && !(await confirmDiscard())) return false
  return true
})
router.afterEach((to, from, failure) => {
  const detail = pendingDetail === undefined ? detailFromLocation(to.params, to.query) : pendingDetail
  pendingDetail = undefined
  if (failure || !authenticated.value || !permissionState.ready) return
  const page = to.meta.page
  if (!page || !can(menuPerm(page))) {
    active.value = firstAllowedPage()
    return
  }
  sessionStorage.removeItem(NAVIGATION_KEY)
  const samePageWithoutDetail = active.value === page && !detail && !historyNavigation
  active.value = page
  if (!samePageWithoutDetail) pageKey.value++
  if (detail) sessionStorage.setItem(NAVIGATION_KEY, JSON.stringify(detail))
  cancelRestoreScroll?.()
  const saved = historyNavigation ? scrollPositions.get(historyPosition()) : undefined
  historyNavigation = false
  if (saved) restoreScroll(saved)
  else if (!samePageWithoutDetail) contentArea.value?.scrollTo({ top: 0 })
})

// 管理员设置或重置密码后，首次登录只拿到改密凭据，修改成功后才建立会话。
const passwordDialog = ref(false)
const passwordChange = ref({ required: false, token: '', current: '' })
function startSession(data, username) {
  sessionStore.start(data, username)
  // 登录前打开的深链接（例如通知中的告警详情）在登录后继续打开。
  applyRoute()
  loginForm.value.password = ''
  if (realtimeAllowed()) connect()
}

async function login() {
  loginLoading.value = true
  try {
    const data = await api('/api/v1/auth/login', { method: 'POST', body: JSON.stringify(loginForm.value) })
    if (data.passwordChangeRequired) {
      passwordChange.value = { required: true, token: data.changeToken, current: loginForm.value.password }
      passwordDialog.value = true
      return
    }
    startSession(data, loginForm.value.username)
  } catch (error) {
    notifyError(error)
  } finally {
    loginLoading.value = false
  }
}

function passwordChanged(data) {
  const forced = passwordChange.value.required
  passwordChange.value = { required: false, token: '', current: '' }
  if (forced) {
    startSession(data, loginForm.value.username)
  } else {
    stopRealtime()
    startSession(data, identity.value.user)
  }
  UiMessage.success('密码已修改，其他登录已失效')
}

function logout() {
  stopRealtime()
  // 先关闭直播弹窗（卸载时释放播放会话），再清除身份与直播状态缓存。
  const currentIdentity = {
    tenant: identity.value.tenant || session.tenant,
    user: identity.value.user || session.user
  }
  resetAIConversation({ persist: false })
  sessionStore.signOut()
  // 在 signOut() 触发的 resetHandlers 结束后再清浏览器历史，防止被 dispose() 重新写回。
  try {
    clearAIHistory(localStorage, currentIdentity)
  } catch {
    /* 存储不可用时没有可清理的记录。 */
  }
  try {
    clearHealthInspection(window.sessionStorage, currentIdentity)
  } catch {
    /* 存储不可用时没有可清理的记录。 */
  }
}

function toggleQuickTheme() {
  setThemeMode(isDark.value ? 'light' : 'dark')
}
function handleAccountCommand(command) {
  if (command === 'logout') logout()
  if (command === 'password') {
    passwordChange.value = { required: false, token: '', current: '' }
    passwordDialog.value = true
  }
}

function openPage(name, detail, { force = false, confirmed = true } = {}) {
  if (!pages[name] || !can(menuPerm(name))) return
  navOpen.value = false
  // 已在当前页面且没有新的定位条件时不再新增历史记录，也不重新打开页面。
  if (active.value === name && !detail && !force) return
  pendingDetail = detail || null
  navigationConfirmed = confirmed
  void router.push({ ...locationFor(name, detail), force: true })
}

// 用户主动切换页面（菜单、页面内跳转、告警弹窗）：离开有未保存修改的页面前先确认。
// options.onDone 在确实切换后调用（例如全局告警弹窗据此关闭对应提示）。
async function navigate(name, detail, options) {
  if ((name !== active.value || detail) && !(await confirmDiscard())) return
  openPage(name, detail)
  options?.onDone?.()
}

function toggleNavigation() {
  if (narrow.value) navOpen.value = !navOpen.value
  else collapsed.value = !collapsed.value
}

function closeNavigationOnEscape(event) {
  if (event.key === 'Escape') navOpen.value = false
}

function openAlertSettings() {
  globalAlertPopup.value?.openSettings()
}

async function downloadRuleLogs(deviceId, triggeredAt, windowMinutes) {
  if (!can('GET /api/v1/raw-messages') || !can('POST /api/v1/raw-messages/download')) {
    UiMessage.warning('规则联动请求下载报文日志，当前账号无下载权限')
    return
  }
  const mins = Math.min(10080, Math.max(1, Number(windowMinutes) || 30))
  const anchor = Number(triggeredAt) > 0 ? Number(triggeredAt) : Date.now()
  const start = anchor - mins * 60 * 1000
  const end = anchor + 60 * 1000
  const params = new URLSearchParams({
    page: '1',
    pageSize: '100',
    start: String(start),
    end: String(end)
  })
  if (deviceId) params.set('deviceId', deviceId)
  try {
    const data = await api(`/api/v1/raw-messages?${params.toString()}`)
    const ids = (data.items || []).map(item => item.messageId).filter(Boolean)
    if (!ids.length) {
      UiMessage.info(`规则联动：${deviceId || '触发设备'} 近 ${mins} 分钟内暂无原始报文可下载`)
      return
    }
    const stamp = new Date(anchor).toISOString().slice(0, 19).replace(/[-:T]/g, '')
    await download('/api/v1/raw-messages/download', `告警复盘日志_${deviceId || 'all'}_${stamp}.zip`, {
      method: 'POST',
      body: JSON.stringify({ messageIds: ids })
    })
    UiMessage.success(`规则联动：已自动下载 ${ids.length} 条复盘日志到本地`)
  } catch (error) {
    notifyError(error)
  }
}

function handleUIAction(payload) {
  try {
    const event = JSON.parse(payload)
    const action = event?.action || {}
    const type = String(action.type || '').trim().toUpperCase()
    const targetDeviceId = String(action.deviceId || event?.deviceId || '').trim()

    if (type === 'DISABLE_DEVICE') {
      UiMessage.warning(`规则联动：已自动停用设备 ${targetDeviceId || '触发设备'} 并置为离线`)
      return
    }
    if (type === 'MAINTENANCE_SILENCE') {
      const mins = Number(action.durationMinutes) || 60
      UiMessage.info(`规则联动：设备 ${targetDeviceId || '触发设备'} 已进入检修静默（${mins} 分钟）`)
      return
    }
    if (type === 'SNAPSHOT_EVIDENCE') {
      UiMessage.success('规则联动：已自动留存复盘证据包至告警附件')
      return
    }
    if (type === 'TRIGGER_AI_DIAGNOSIS') {
      UiMessage.info('规则联动：已自动启动 AI 告警归因分析')
      return
    }
    if (type === 'CAPTURE_CAMERA_SNAPSHOT') {
      UiMessage.success('规则联动：已触发关联摄像头自动抓拍留证')
      return
    }
    if (type === 'LOCATE_FLOORPLAN') {
      if (!can('menu:floorplan')) return
      if (active.value !== 'floorplan' && hasUnsaved()) {
        UiMessage.warning(`规则联动请求定位平面图点位「${targetDeviceId || '触发设备'}」，当前有未保存修改，未自动跳转`)
        return
      }
      const detail = {}
      if (event?.floorId) detail.floorId = event.floorId
      if (event?.pointId) detail.pointId = event.pointId
      openPage('floorplan', Object.keys(detail).length ? detail : null)
      UiMessage.warning(
        event?.pointId
          ? `规则联动：已在平面监控定位并高亮「${targetDeviceId || '触发设备'}」`
          : `规则联动：已打开平面监控（设备 ${targetDeviceId || '触发设备'} 尚未布点）`
      )
      return
    }
    if (type === 'QUERY_DEVICE') {
      if (!can('menu:devices')) return
      if (active.value !== 'devices' && hasUnsaved()) {
        UiMessage.warning(`规则联动请求查看设备「${targetDeviceId || '触发设备'}」，当前有未保存修改，未自动跳转`)
        return
      }
      openPage('devices', targetDeviceId ? { deviceId: targetDeviceId } : null)
      UiMessage.warning(`规则联动：已打开设备「${targetDeviceId || '触发设备'}」详情`)
      return
    }
    if (type === 'OPEN_RAW_WINDOW') {
      if (!can('menu:raw')) return
      if (active.value !== 'raw' && hasUnsaved()) {
        UiMessage.warning('规则联动请求查看告警时段原始报文，当前有未保存修改，未自动跳转')
        return
      }
      const mins = Math.min(10080, Math.max(1, Number(action.windowMinutes) || 30))
      const anchor = Number(event?.triggeredAt) > 0 ? Number(event.triggeredAt) : Date.now()
      openPage('raw', {
        ...(targetDeviceId ? { deviceId: targetDeviceId } : {}),
        start: anchor - mins * 60 * 1000,
        end: anchor + 60 * 1000
      })
      UiMessage.warning(`规则联动：已打开「${targetDeviceId || '触发设备'}」告警前 ${mins} 分钟原始报文`)
      return
    }
    if (type === 'DOWNLOAD_LOGS') {
      void downloadRuleLogs(targetDeviceId, event?.triggeredAt, action.windowMinutes)
      return
    }
    if (type === 'OPEN_PAGE' && linkablePages.has(action.page)) {
      // 自动跳转不能打断正在填写的表单：有未保存修改时只提示，由用户自行打开。
      if (action.page !== active.value && hasUnsaved()) {
        UiMessage.warning(`规则联动请求打开「${pages[action.page]?.title || action.page}」，当前有未保存的修改，未自动跳转`)
        return
      }
      const detail =
        action.page === 'alarms' && event?.alarmId
          ? { alarmId: event.alarmId }
          : (action.page === 'raw' || action.page === 'devices') && targetDeviceId
            ? { deviceId: targetDeviceId }
            : null
      openPage(action.page, detail)
      UiMessage.warning(`规则联动：已打开${pages[action.page]?.title || '业务页面'}`)
    }
  } catch {
    // 忽略格式错误或不支持的联动动作。
  }
}

function connect() {
  startRealtime((topic, payload, meta) => {
    if (topic.includes('/ui-action/')) handleUIAction(payload)
    window.dispatchEvent(new CustomEvent('iot:realtime', { detail: toRealtimeEvent(topic, payload, meta?.added) }))
  })
}

// 并发请求可能同时返回 401，只在第一次退出并提示一次。
function unauthorized() {
  if (!authenticated.value) return
  logout()
  UiMessage.error('登录已过期，请重新登录')
}

// 其他标签页登录了另一身份或已退出时，本页同步，避免用新令牌显示旧身份。
function onStorage(event) {
  if (!['iot_token', 'iot_tenant', 'iot_user'].includes(event.key)) return
  if (!authenticated.value) {
    if (session.token) window.location.reload()
    return
  }
  if (!session.token) {
    logout()
    UiMessage.info('已在其他标签页退出登录')
    return
  }
  if (session.tenant !== identity.value.tenant || session.user !== identity.value.user) window.location.reload()
}

// 浏览器标签标题显示当前页面，多个标签页和历史记录可以区分。
watch(
  () => (authenticated.value ? current.value.title : ''),
  title => {
    if (typeof document !== 'undefined') document.title = title ? `${title} · 烽哨 FirePulse` : '烽哨 FirePulse · 消防物联网管理平台'
  },
  { immediate: true }
)

// 实时通道连续失败或已停止时在顶栏提示，避免误以为看到的是实时告警。
const realtimeNotice = computed(() => {
  if (!authenticated.value) return ''
  if (realtimeStatus.state === 'stopped') return '实时告警已停止，请刷新页面'
  if (realtimeStatus.state === 'retrying' && realtimeStatus.failures >= 2) {
    const last = realtimeStatus.lastOk ? new Date(realtimeStatus.lastOk).toLocaleTimeString('zh-CN', { hour12: false }) : ''
    return last ? `实时数据中断，最近更新 ${last}，正在重试` : '实时数据连接失败，正在重试'
  }
  return ''
})

onMounted(async () => {
  window.addEventListener('iot:unauthorized', unauthorized)
  window.addEventListener('storage', onStorage)
  window.addEventListener('focus', syncOnFocus)
  window.addEventListener('keydown', closeNavigationOnEscape)
  await syncIdentity()
  if (authenticated.value && realtimeAllowed()) connect()
})

onBeforeUnmount(() => {
  window.removeEventListener('iot:unauthorized', unauthorized)
  window.removeEventListener('storage', onStorage)
  window.removeEventListener('focus', syncOnFocus)
  window.removeEventListener('keydown', closeNavigationOnEscape)
  stopRealtime()
})
</script>

<template>
  <ui-config-provider>
    <div v-if="!authenticated" class="login-page">
      <button
        type="button"
        class="login-theme-toggle"
        :aria-label="isDark ? '切换为浅色模式' : '切换为深色模式'"
        :title="isDark ? '切换为浅色模式' : '切换为深色模式'"
        @click="toggleQuickTheme"
      >
        <component :is="isDark ? Sun : Moon" />
        <span>{{ isDark ? '浅色模式' : '深色模式' }}</span>
      </button>
      <section class="login-brand-panel" aria-hidden="true">
        <div class="login-brand-panel__top">
          <img class="login-brand-panel__logo" :src="isDark ? '/firepulse-sidebar-dark.svg' : '/firepulse-sidebar.svg'" alt="" />
          <span class="login-chip">消防物联网管理平台</span>
        </div>
        <div class="login-brand-panel__copy">
          <p class="login-eyebrow">智慧消防 · 全域感知</p>
          <h1>连接现场设备<br /><em>守护每一处安全</em></h1>
          <p>从设备接入、实时监测到告警处置，在一个工作台掌握现场运行情况。</p>
        </div>
        <ul class="login-features">
          <li>
            <Network />
            <div><strong>多协议接入</strong><span>类 JetLinks 预编译协议包 / MQTT / HTTP / TCP / UDP 设备统一登记</span></div>
          </li>
          <li>
            <Bell />
            <div><strong>实时告警</strong><span>设备上报告警与规则告警在同一处确认和处置</span></div>
          </li>
          <li>
            <ClipboardCheck />
            <div><strong>智能巡检</strong><span>在线情况、上报时效与活动告警一次汇总</span></div>
          </li>
        </ul>
      </section>
      <section class="login-form-panel">
        <form class="login-form" @submit.prevent="login">
          <img class="login-form__logo" :src="isDark ? '/firepulse-sidebar-dark.svg' : '/firepulse-sidebar.svg'" alt="烽哨 FirePulse" />
          <h2>欢迎使用烽哨</h2>
          <p class="login-form__lead">登录账户，进入消防物联网工作台</p>
          <div class="login-fields">
            <div class="login-field">
              <label for="username">用户名</label>
              <ui-input
                id="username"
                v-model="loginForm.username"
                size="large"
                autocomplete="username"
                placeholder="请输入用户名"
                required
              />
            </div>
            <div class="login-field">
              <label for="password">密码</label>
              <ui-input
                id="password"
                v-model="loginForm.password"
                size="large"
                type="password"
                show-password
                autocomplete="current-password"
                placeholder="请输入密码"
                required
              />
            </div>
          </div>
          <ui-button native-type="submit" type="primary" size="large" class="login-submit" :loading="loginLoading">进入平台</ui-button>
          <p class="login-help">账户由管理员分配，按授权访问设备和功能</p>
        </form>
      </section>
    </div>

    <div v-else class="app-shell" :class="{ 'is-collapsed': collapsed && !narrow, 'is-nav-open': navOpen }">
      <aside v-if="!immersiveWallboard" class="app-sidebar" :inert="narrow && !navOpen ? true : undefined">
        <div class="app-sidebar__brand">
          <img :src="isDark ? '/firepulse-sidebar-dark.svg' : '/firepulse-sidebar.svg'" alt="烽哨 FirePulse" />
          <button v-if="narrow" type="button" class="app-sidebar__close" aria-label="关闭菜单" @click="navOpen = false"><X /></button>
        </div>
        <div v-if="!collapsed || narrow" class="app-sidebar__search">
          <Search aria-hidden="true" />
          <input
            ref="menuSearch"
            v-model="menuQuery"
            type="search"
            placeholder="搜索功能"
            aria-label="搜索功能菜单"
            @keydown.enter.prevent="openFirstMatch"
            @keydown.esc="menuQuery = ''"
          />
        </div>
        <nav class="app-sidebar__nav" aria-label="主导航">
          <p v-if="!shownGroups.length" class="nav-empty">没有匹配的功能</p>
          <section v-for="group in shownGroups" :key="group.label" class="nav-group">
            <p class="nav-group__label">{{ group.label }}</p>
            <button
              v-for="name in group.items"
              :key="name"
              type="button"
              class="nav-item"
              :class="{ 'is-active': active === name }"
              :aria-label="pages[name].title"
              :title="collapsed && !narrow ? pages[name].title : undefined"
              :aria-current="active === name ? 'page' : undefined"
              @click="navigate(name)"
            >
              <component :is="pages[name].icon" />
              <span>{{ pages[name].title }}</span>
            </button>
          </section>
        </nav>
      </aside>
      <div v-if="navOpen && !immersiveWallboard" class="app-sidebar-mask" @click="navOpen = false" />

      <div class="app-main">
        <header v-if="!immersiveWallboard" class="app-topbar">
          <div class="app-topbar__left">
            <button
              ref="navToggle"
              type="button"
              class="icon-button app-topbar__toggle"
              :aria-label="narrow ? '打开菜单' : collapsed ? '展开菜单' : '折叠菜单'"
              :aria-expanded="narrow ? navOpen : !collapsed"
              @click="toggleNavigation"
            >
              <component :is="narrow ? Menu : collapsed ? PanelLeftOpen : PanelLeftClose" />
            </button>
            <nav class="app-breadcrumb" aria-label="当前位置">
              <span v-if="currentGroup">{{ currentGroup }}</span>
              <ChevronRight v-if="currentGroup" />
              <strong>{{ current.title }}</strong>
            </nav>
          </div>
          <div class="app-topbar__actions">
            <button
              v-if="realtimeNotice"
              class="topbar-button realtime-notice"
              type="button"
              role="status"
              :title="`${realtimeNotice}，点击立即重试`"
              :aria-label="`${realtimeNotice}，点击立即重试`"
              @click="retryRealtime"
            >
              <span class="realtime-notice__dot" aria-hidden="true" /><span>{{ realtimeNotice }}</span>
            </button>
            <button
              class="topbar-button"
              type="button"
              :aria-label="isDark ? '切换为浅色模式' : '切换为深色模式'"
              :title="isDark ? '当前深色模式，点击切换浅色' : '当前浅色模式，点击切换深色'"
              @click="toggleQuickTheme"
            >
              <component :is="isDark ? Sun : Moon" /><span>{{ isDark ? '浅色' : '深色' }}</span>
            </button>
            <TopbarWorkflowRuns v-if="permissionState.ready && can('GET /api/v1/ai/runs')" />
            <button v-if="can('menu:alarms')" class="topbar-button" type="button" aria-label="告警提醒设置" @click="openAlertSettings">
              <Settings2 /><span>告警提醒</span>
            </button>
            <ui-dropdown class="account-dropdown" trigger="click" @command="handleAccountCommand">
              <button class="account" type="button" aria-label="打开用户菜单">
                <span class="account__avatar" aria-hidden="true">{{ currentRole.slice(0, 1) }}</span>
                <span class="account__copy"
                  ><strong>{{ displayUser }}</strong
                  ><small v-if="currentRole && currentRole !== displayUser" :title="currentRole">{{ currentRole }}</small></span
                >
                <ChevronDown class="account__chevron" />
              </button>
              <template #dropdown>
                <ui-dropdown-menu>
                  <ui-dropdown-item v-if="identity.role !== 'admin'" command="password"><KeyRound />修改密码</ui-dropdown-item>
                  <ui-dropdown-item command="logout"><LogOut />退出登录</ui-dropdown-item>
                </ui-dropdown-menu>
              </template>
            </ui-dropdown>
          </div>
        </header>
        <main
          ref="contentArea"
          class="app-content"
          :class="{ 'app-content--full': current.layout === 'full', 'app-content--immersive': immersiveWallboard }"
          @scroll.passive="rememberScroll"
        >
          <header v-if="showHeader" class="page-header">
            <h1>{{ current.title }}</h1>
            <p v-if="current.sub">{{ current.sub }}</p>
          </header>
          <RouterView v-if="permissionState.ready && hasActivePage" v-slot="{ Component }">
            <component :is="Component" v-if="Component" :key="`${active}-${pageKey}`" @navigate="navigate" />
          </RouterView>
          <ui-empty v-else-if="permissionState.ready" description="尚未分配菜单权限，请联系管理员" />
        </main>
      </div>
    </div>
    <GlobalAlertPopup v-if="authenticated && permissionState.ready && can('menu:alarms') && !immersiveWallboard" ref="globalAlertPopup" @navigate="navigate" />
    <PasswordChangeDialog
      v-model="passwordDialog"
      :required="passwordChange.required"
      :change-token="passwordChange.token"
      :current-password="passwordChange.current"
      @changed="passwordChanged"
    />
  </ui-config-provider>
</template>
