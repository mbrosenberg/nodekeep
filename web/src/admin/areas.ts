import type { IconName } from '../components/Icon'

export type AreaPath = `/admin/${'apps' | 'host' | 'security' | 'automation' | 'platform' | 'activity'}`

export interface Area {
  path: AreaPath
  name: string
  icon: IconName
  /** Placeholder of the filter field. Areas without one have nothing to filter. */
  filter?: string
}

/** Areas in the sidebar and in the bottom navigation. */
export const areas: Area[] = [
  { path: '/admin/apps', name: 'Apps', icon: 'apps', filter: 'Filter stacks, containers, and images…' },
  { path: '/admin/host', name: 'Host', icon: 'host', filter: 'Filter controls, runs, and audit events…' },
  { path: '/admin/security', name: 'Security', icon: 'security', filter: 'Filter vulnerabilities and secrets…' },
  { path: '/admin/automation', name: 'Automation', icon: 'automation', filter: 'Filter snapshots and updates…' },
  { path: '/admin/platform', name: 'Platform', icon: 'platform' },
]

export const activity: Area = { path: '/admin/activity', name: 'Activity', icon: 'activity', filter: 'Filter runs and audit events…' }
