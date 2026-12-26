import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { api, session as storage, type LoginResult } from '../api.ts'

/** Who is signed in. Empty strings when signed out. */
export interface Identity {
  tenant: string
  user: string
  role: string
  /** Names of a platform user's roles; empty for the built-in administrator. */
  roleNames: string[]
}

function savedPermissions(): string[] | null {
  try {
    const value = JSON.parse(localStorage.getItem('iot_permissions') || 'null')
    return Array.isArray(value) ? value : null
  } catch {
    return null
  }
}

// Clean-up of state kept outside the store (AI conversation, alert queue)
// registers here and runs on sign-out.
const resetHandlers = new Set<() => void>()

/**
 * The signed-in session: identity, effective permissions and their access
 * version. The token itself stays in localStorage (api.ts reads it per
 * request), which also lets other tabs observe sign-in and sign-out.
 */
export const useSessionStore = defineStore('session', () => {
  const authenticated = ref(Boolean(storage.token))
  const identity = ref<Identity>({ tenant: storage.tenant, user: storage.user, role: storage.role, roleNames: [] })
  const items = ref<string[]>(savedPermissions() || (storage.role === 'admin' ? ['*'] : []))
  /** True once permissions were confirmed by the server for this session. */
  const ready = ref(false)
  const accessVersion = ref(storage.accessVersion)
  const enabledMenus = ref<string[] | null>(null)
  const capabilities = ref<Record<string, unknown> | null>(null)

  const isAdmin = computed(() => identity.value.role === 'admin')

  function menuEnabled(page: string): boolean {
    if (!enabledMenus.value) return true
    const target = page === 'wallboard' ? 'dashboard' : page
    return enabledMenus.value.includes(target)
  }

  function can(permission: string | string[]): boolean {
    if (Array.isArray(permission)) return permission.some(can)
    if (permission === 'menu:wallboard') return can('menu:dashboard')
    if (permission.startsWith('menu:') && !menuEnabled(permission.slice(5))) {
      return false
    }
    if (items.value.includes('*')) return true
    if (permission === 'menu:hazards' && items.value.includes('menu:inspection')) return true
    return items.value.includes(permission)
  }

  function applyAccessVersion(value = '') {
    localStorage.setItem('iot_access_version', value)
    accessVersion.value = value
  }

  function setPermissions(values: string[]) {
    items.value = values
    ready.value = true
    localStorage.setItem('iot_permissions', JSON.stringify(values))
  }

  function applyCapabilities(caps: Record<string, unknown> | null) {
    if (!caps) return
    capabilities.value = caps
    enabledMenus.value = Array.isArray(caps.enabledMenus) ? (caps.enabledMenus as string[]) : null
  }

  async function fetchCapabilities(): Promise<Record<string, unknown> | null> {
    try {
      return await api('/api/v1/capabilities')
    } catch {
      /* Capabilities fall back to full static menu when unavailable. */
      return null
    }
  }

  async function loadCapabilities() {
    applyCapabilities(await fetchCapabilities())
  }

  /** Starts a session from a login or password-change response. */
  function start(data: LoginResult, username: string) {
    storage.save(data, username)
    identity.value = { tenant: data.tenantId || '', user: username, role: data.role || '', roleNames: data.roleNames || [] }
    authenticated.value = true
    accessVersion.value = String(data.accessVersion || '')
    setPermissions(data.permissions || [])
    void loadCapabilities()
  }

  /** Reloads permissions and active plugin capabilities from the server. */
  async function refresh() {
    const [me, caps] = await Promise.all([api('/api/v1/auth/me'), fetchCapabilities()])
    applyAccessVersion(String(me.accessVersion ?? ''))
    setPermissions(me.permissions || [])
    identity.value = { ...identity.value, roleNames: Array.isArray(me.roleNames) ? me.roleNames : [] }
    applyCapabilities(caps)
    return me
  }

  /** Signs out locally: clears storage, the store and every registered module state. */
  function signOut() {
    for (const reset of resetHandlers) reset()
    storage.clear()
    authenticated.value = false
    identity.value = { tenant: '', user: '', role: '', roleNames: [] }
    items.value = []
    ready.value = false
    accessVersion.value = ''
    enabledMenus.value = null
    capabilities.value = null
  }

  return {
    authenticated,
    identity,
    items,
    ready,
    accessVersion,
    enabledMenus,
    capabilities,
    isAdmin,
    menuEnabled,
    can,
    applyAccessVersion,
    setPermissions,
    start,
    refresh,
    signOut
  }
})

/** Registers clean-up that must run when the session ends; returns its removal. */
export function onSessionReset(reset: () => void): () => void {
  resetHandlers.add(reset)
  return () => resetHandlers.delete(reset)
}
