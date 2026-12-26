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
  Monitor,
  Network,
  ShieldCheck,
  SlidersHorizontal,
  Video,
  Wrench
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
  wallboard: Monitor,
  floorplan: MapIcon,
  cameras: Video,
  alarms: Bell,
  inspection: ClipboardCheck,
  hazards: Wrench,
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
      ...(name === 'ai' || name === 'wallboard' ? { layout: 'full' as const } : {})
    }
  ])
)

export const menuGroups: MenuGroup[] = [
  { label: '运行监控', items: ['dashboard', 'wallboard', 'floorplan', 'cameras', 'alarms', 'rules', 'notifications'] },
  { label: '设备与场所', items: ['sites', 'products', 'devices'] },
  { label: '协议与调试', items: ['protocols', 'raw', 'integration'] },
  { label: '智能运维', items: ['ai', 'inspection', 'hazards', 'knowledge'] },
  { label: '系统管理', items: ['aiProviders', 'access'] }
]
