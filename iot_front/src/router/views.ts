import { defineAsyncComponent, h, type Component } from 'vue'
import type { RouteComponent } from 'vue-router'
import PageLoadState from '../components/layout/PageLoadState.vue'

const lazyView = (loader: () => Promise<Component>): RouteComponent => {
  const view = defineAsyncComponent({
    loader,
    loadingComponent: PageLoadState,
    errorComponent: { render: () => h(PageLoadState, { failed: true }) },
    delay: 200,
    timeout: 30000
  })
  return { name: 'PageLoader', render: () => h(view) }
}

export const pageViews: Record<string, RouteComponent> = {
  dashboard: lazyView(() => import('../views/DashboardView.vue')),
  wallboard: lazyView(() => import('../views/WallboardView.vue')),
  sites: lazyView(() => import('../views/SitesView.vue')),
  floorplan: lazyView(() => import('../views/FloorMonitorView.vue')),
  cameras: lazyView(() => import('../views/CamerasView.vue')),
  devices: lazyView(() => import('../views/DevicesView.vue')),
  products: lazyView(() => import('../views/ProductsView.vue')),
  protocols: lazyView(() => import('../views/ProtocolsView.vue')),
  integration: lazyView(() => import('../views/TestDeviceView.vue')),
  alarms: lazyView(() => import('../views/AlarmsView.vue')),
  inspection: lazyView(() => import('../views/HealthInspectionView.vue')),
  hazards: lazyView(() => import('../views/HazardsView.vue')),
  raw: lazyView(() => import('../views/RawView.vue')),
  rules: lazyView(() => import('../views/RulesView.vue')),
  notifications: lazyView(() => import('../views/NotificationsView.vue')),
  knowledge: lazyView(() => import('../views/KnowledgeView.vue')),
  ai: lazyView(() => import('../views/AiView.vue')),
  aiProviders: lazyView(() => import('../views/AiProvidersView.vue')),
  access: lazyView(() => import('../views/AccessView.vue'))
}
