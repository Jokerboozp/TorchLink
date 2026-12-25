import type { RouteComponent, RouteRecordRaw } from 'vue-router'
import { pathOf } from './paths.ts'

declare module 'vue-router' {
  interface RouteMeta {
    /** The menu page the route shows; empty for addresses that match no page. */
    page: string
    /** Rule linkage (OPEN_PAGE actions) may open this page. */
    linkable?: boolean
    /** Page layout mode ('full' removes default content padding/header). */
    layout?: 'full'
  }
}

export interface PageRouteDef {
  name: string
  linkable?: boolean
  layout?: 'full'
  props?: Record<string, unknown>
}

// Every menu page, in menu order.
export const PAGES: PageRouteDef[] = [
  { name: 'dashboard', linkable: true },
  { name: 'floorplan', linkable: true },
  { name: 'alarms', linkable: true },
  { name: 'notifications' },
  { name: 'inspection', linkable: true },
  { name: 'hazards' },
  { name: 'raw', linkable: true },
  { name: 'rules', linkable: true },
  { name: 'devices', linkable: true },
  { name: 'products', linkable: true },
  { name: 'protocols', linkable: true, props: { section: 'protocols' } },
  { name: 'integration', linkable: true },
  { name: 'ai', linkable: true, layout: 'full' },
  { name: 'knowledge', linkable: true },
  { name: 'aiProviders' },
  { name: 'sites' },
  { name: 'access' }
]

/** Pages that rule linkage may open. */
export const linkablePages = new Set(PAGES.filter(page => page.linkable).map(page => page.name))

const empty: RouteComponent = { render: () => null }

export function createRoutes(resolveView?: (page: string) => RouteComponent | undefined): RouteRecordRaw[] {
  const componentFor = (page: string): RouteComponent => resolveView?.(page) || empty
  return [
    ...PAGES.map(({ name, linkable, layout, props }) => ({
      path: pathOf(name),
      name,
      component: componentFor(name),
      ...(props ? { props } : {}),
      meta: { page: name, linkable, layout }
    })),
    {
      path: '/alarms/:alarmId',
      name: 'alarmDetail',
      component: componentFor('alarms'),
      meta: { page: 'alarms', linkable: true }
    },
    { path: '/:pathMatch(.*)*', name: 'unknown', component: empty, meta: { page: '' } }
  ]
}

export const routes: RouteRecordRaw[] = createRoutes()
