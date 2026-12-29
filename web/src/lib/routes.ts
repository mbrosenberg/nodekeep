import type { IconName } from '../components/Icon'

/** The views of the administration area. Each has an address of its own. */
export type View = 'apps' | 'security' | 'host' | 'containers' | 'firewall' | 'backups' | 'secrets' | 'activity' | 'settings'

export interface NavItem {
  view: View
  path: string
  name: string
  icon: IconName
}

/** What administrators work with most: their applications, and what threatens them. */
export const primaryNav: NavItem[] = [
  { view: 'apps', path: '/admin/apps', name: 'Apps', icon: 'apps' },
  { view: 'security', path: '/admin/security', name: 'Security', icon: 'security' },
]

/** The host and the services that every application relies on. */
export const platformNav: NavItem[] = [
  { view: 'host', path: '/admin/platform/host', name: 'Host', icon: 'host' },
  { view: 'containers', path: '/admin/platform/containers', name: 'Containers', icon: 'app' },
  { view: 'firewall', path: '/admin/platform/firewall', name: 'Firewall', icon: 'firewall' },
  { view: 'backups', path: '/admin/backups', name: 'Backups', icon: 'backup' },
  { view: 'secrets', path: '/admin/secrets', name: 'Secrets', icon: 'lock' },
]

export const utilityNav: NavItem[] = [
  { view: 'activity', path: '/admin/activity', name: 'Activity', icon: 'activity' },
  { view: 'settings', path: '/admin/settings', name: 'Settings', icon: 'settings' },
]

export const allNav = [...primaryNav, ...platformNav, ...utilityNav]

/** Where the first view of the platform is, for navigation that has one entry for all of them. */
export const PLATFORM_HOME = '/admin/platform/host'

/** Addresses of earlier versions, and shorter ones, with the view that has taken their place. */
const moved: Record<string, string> = {
  '/admin': '/admin/apps',
  '/admin/host': PLATFORM_HOME,
  '/admin/platform': PLATFORM_HOME,
  '/admin/containers': '/admin/platform/containers',
  '/admin/firewall': '/admin/platform/firewall',
  '/admin/automation': '/admin/backups',
  '/admin/platform/backups': '/admin/backups',
  '/admin/platform/secrets': '/admin/secrets',
  '/admin/platform/settings': '/admin/settings',
}

export type Destination = { view: View } | { redirect: string }

/**
 * What an address within the administration area shows. Addresses that no
 * longer exist lead to the view that has their content, with their parameters,
 * and unknown ones to the applications.
 */
export function resolveRoute(path: string, search: string): Destination {
  const parameters = new URLSearchParams(search)
  // The secrets were a tab of Security.
  if (path === '/admin/security' && parameters.get('tab') === 'secrets') {
    parameters.delete('tab')
    return { redirect: withSearch('/admin/secrets', parameters) }
  }
  const item = allNav.find((candidate) => candidate.path === path)
  if (item) return { view: item.view }
  const target = moved[path]
  return { redirect: target ? withSearch(target, parameters) : '/admin/apps' }
}

function withSearch(path: string, parameters: URLSearchParams): string {
  const search = parameters.toString()
  return search ? `${path}?${search}` : path
}
