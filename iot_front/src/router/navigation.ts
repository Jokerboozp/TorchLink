import type { Component } from 'vue'
import {
  Bell,
  Bot,
  Boxes,
  BrainCircuit,
  Building2,
  ClipboardCheck,
  Cpu,
  FileText,
  FlaskConical,
  LayoutDashboard,
  Library,
  Map as MapIcon,
  Megaphone,
  Network,
  ShieldCheck,
  SlidersHorizontal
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
  floorplan: MapIcon,
  alarms: Bell,
  inspection: ClipboardCheck,
  raw: FileText,
  rules: SlidersHorizontal,
  notifications: Megaphone,
  devices: Cpu,
  products: Boxes,
  protocols: Network,
  integration: FlaskConical,
  ai: Bot,
  knowledge: Library,
  aiProviders: BrainCircuit,
  sites: Building2,
  access: ShieldCheck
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
  { label: '运行监控', items: ['dashboard', 'floorplan', 'alarms', 'notifications', 'inspection', 'raw', 'rules'] },
  { label: '设备与接入', items: ['devices', 'products', 'protocols', 'integration'] },
  { label: '智能助手', items: ['ai', 'knowledge', 'aiProviders'] },
  { label: '消防管理', items: ['sites'] },
  { label: '系统', items: ['access'] }
]
