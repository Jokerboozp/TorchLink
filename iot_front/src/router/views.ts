import { defineAsyncComponent, h, type Component } from 'vue'
import type { RouteComponent } from 'vue-router'
import PageLoadState from '../components/layout/PageLoadState.vue'

// 页面按需加载：慢网络显示加载提示，加载失败（如升级后旧文件已不存在）提示刷新。
const lazyView = (loader: () => Promise<Component>): RouteComponent =>
  defineAsyncComponent({
    loader,
    loadingComponent: PageLoadState,
    errorComponent: { render: () => h(PageLoadState, { failed: true }) },
    delay: 200,
    timeout: 30000
  })

const ProtocolsView = lazyView(() => import('../views/ProtocolsView.vue'))

export const pageViews: Record<string, RouteComponent> = {
  dashboard: lazyView(() => import('../views/DashboardView.vue')),
  sites: lazyView(() => import('../views/SitesView.vue')),
  devices: lazyView(() => import('../views/DevicesView.vue')),
  products: lazyView(() => import('../views/ProductsView.vue')),
  profiles: ProtocolsView,
  protocols: ProtocolsView,
  integration: lazyView(() => import('../views/TestDeviceView.vue')),
  cameras: lazyView(() => import('../views/CameraMappingsView.vue')),
  externalData: lazyView(() => import('../views/ExternalDataView.vue')),
  messageTopics: lazyView(() => import('../views/MessageTopicsView.vue')),
  alarms: lazyView(() => import('../views/AlarmsView.vue')),
  inspection: lazyView(() => import('../views/HealthInspectionView.vue')),
  raw: lazyView(() => import('../views/RawView.vue')),
  rules: lazyView(() => import('../views/RulesView.vue')),
  notifications: lazyView(() => import('../views/NotificationsView.vue')),
  knowledge: lazyView(() => import('../views/KnowledgeView.vue')),
  ai: lazyView(() => import('../views/AiView.vue')),
  aiProviders: lazyView(() => import('../views/AiProvidersView.vue')),
  backups: lazyView(() => import('../views/BackupsView.vue')),
  access: lazyView(() => import('../views/AccessView.vue')),
  duty: lazyView(() => import('../views/DutyView.vue')),
  extinguishers: lazyView(() => import('../views/ExtinguishersView.vue')),
  fireStations: lazyView(() => import('../views/FireStationsView.vue')),
  opsOverview: lazyView(() => import('../views/OpsOverviewView.vue')),
  opsMetrics: lazyView(() => import('../views/OpsMetricsView.vue')),
  opsLogs: lazyView(() => import('../views/OpsLogsView.vue')),
  opsDashboards: lazyView(() => import('../views/OpsDashboardsView.vue')),
  opsAlerts: lazyView(() => import('../views/OpsAlertsView.vue')),
  opsCapacity: lazyView(() => import('../views/OpsCapacityView.vue'))
}
