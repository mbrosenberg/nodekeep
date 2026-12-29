import type { IconName } from '../components/Icon'

export interface Area {
  path: string
  name: string
  icon: IconName
  /** Placeholder of the filter field. Areas without one have nothing to filter. */
  filter?: string
}

/** Areas in the sidebar and in the bottom navigation. */
export const areas: Area[] = [
  { path: '/admin/apps', name: 'Apps', icon: 'apps', filter: 'Filter stacks, containers, and images…' },
  { path: '/admin/host', name: 'Host', icon: 'host', filter: 'Filter runs and audit events…' },
  { path: '/admin/security', name: 'Security', icon: 'security', filter: 'Filter secrets, keys, and stacks…' },
  { path: '/admin/automation', name: 'Automation', icon: 'automation' },
  { path: '/admin/platform', name: 'Platform', icon: 'platform' },
]

export const activity: Area = { path: '/admin/activity', name: 'Activity', icon: 'activity', filter: 'Filter runs and audit events…' }
