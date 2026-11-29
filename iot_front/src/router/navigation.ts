import type { Component } from 'vue'
import {
  Activity,
  Bell,
  BellRing,
  Bot,
  Boxes,
  BrainCircuit,
  Building2,
  Cable,
  CalendarDays,
  ClipboardCheck,
  Cpu,
  Database,
  FileText,
  FireExtinguisher,
  FlaskConical,
  Gauge,
  House,
  LayoutDashboard,
  LayoutGrid,
  Library,
  LineChart,
  Megaphone,
  Network,
  ScrollText,
  ShieldCheck,
  SlidersHorizontal,
  Video
} from '@lucide/vue'
import { pageGuide } from '../pageGuide.js'

export interface PageMetaItem {
  title: string
  sub?: string
  header?: boolean
  layout?: 'full'
  icon: Component
}

export interface MenuGroup {
  label: string
  items: string[]
}

const pageIcons: Record<string, Component> = {
  dashboard: LayoutDashboard,
  alarms: Bell,
  inspection: ClipboardCheck,
  raw: FileText,
  rules: SlidersHorizontal,
  notifications: Megaphone,
  devices: Cpu,
  products: Boxes,
  profiles: Cable,
  protocols: Network,
  cameras: Video,
  externalData: Cable,
  messageTopics: Network,
  integration: FlaskConical,
  ai: Bot,
  knowledge: Library,
  aiProviders: BrainCircuit,
  backups: Database,
  access: ShieldCheck,
  duty: CalendarDays,
  extinguishers: FireExtinguisher,
  fireStations: House,
  sites: Building2,
  opsOverview: Gauge,
  opsMetrics: LineChart,
  opsLogs: ScrollText,
  opsDashboards: LayoutGrid,
  opsAlerts: BellRing,
  opsCapacity: Activity
}

const guide = pageGuide as Record<string, { title: string; sub?: string; header?: boolean }>

// layout=full 的页面占满内容高度；header=false 的页面使用自己的介绍区。
export const pages: Record<string, PageMetaItem> = Object.fromEntries(
  Object.entries(pageIcons).map(([name, icon]) => [
    name,
    {
      ...guide[name],
      icon,
      ...(name === 'ai' ? { layout: 'full' as const } : {})
    }
  ])
)

export const menuGroups: MenuGroup[] = [
  { label: '运行监控', items: ['dashboard', 'alarms', 'notifications', 'inspection', 'raw', 'rules'] },
  {
    label: '设备与接入',
    items: ['devices', 'products', 'profiles', 'protocols', 'cameras', 'externalData', 'messageTopics', 'integration']
  },
  { label: '智能助手', items: ['ai', 'knowledge', 'aiProviders'] },
  { label: '消防管理', items: ['sites', 'duty', 'extinguishers', 'fireStations'] },
  { label: '运维中心', items: ['opsOverview', 'opsMetrics', 'opsLogs', 'opsDashboards', 'opsAlerts', 'opsCapacity'] },
  { label: '系统', items: ['backups', 'access'] }
]
