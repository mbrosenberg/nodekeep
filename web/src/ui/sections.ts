import type { LinkProps } from '@tanstack/react-router'
import type { IconName } from './icons'

export interface Tab {
  title: string
  link: LinkProps
}

export interface Entry {
  title: string
  icon: IconName
  link: LinkProps
  /** The parts of its page. Each of them has an address of its own, and the first one that of the entry. */
  tabs?: Tab[]
  /** How the addresses begin that do not begin with that of the entry. */
  also?: string[]
}

/** What the menu has. Each page belongs to one entry. */
export const entries = {
  overview: { title: 'Overview', icon: 'gauge', link: { to: '/' } },
  apps: { title: 'Apps', icon: 'apps', link: { to: '/apps' }, also: ['/add-app', '/containers'] },
  network: {
    title: 'Network',
    icon: 'globe',
    link: { to: '/network' },
    tabs: [
      { title: 'Overview', link: { to: '/network' } },
      { title: 'Addresses', link: { to: '/network/addresses' } },
      { title: 'Names', link: { to: '/network/names' } },
      { title: 'Firewall', link: { to: '/network/firewall' } },
      { title: 'VPN', link: { to: '/network/vpn' } },
    ],
  },
  people: {
    title: 'People',
    icon: 'person',
    link: { to: '/people' },
    also: ['/add-person'],
    tabs: [
      { title: 'People', link: { to: '/people' } },
      { title: 'Groups', link: { to: '/people/groups' } },
    ],
  },
  secrets: { title: 'Secrets', icon: 'key', link: { to: '/secrets' } },
  security: {
    title: 'Security',
    icon: 'shield',
    link: { to: '/security' },
    tabs: [
      { title: 'Overview', link: { to: '/security' } },
      { title: 'Patches', link: { to: '/security/patches' } },
      { title: 'CVEs', link: { to: '/security/cves' } },
      { title: 'Hardening', link: { to: '/security/hardening' } },
    ],
  },
  backups: { title: 'Backups', icon: 'archive', link: { to: '/backups' } },
  automation: {
    title: 'Automation',
    icon: 'steps',
    link: { to: '/automation' },
    tabs: [
      { title: 'Jobs', link: { to: '/automation' } },
      { title: 'Playbooks', link: { to: '/automation/playbooks' } },
    ],
  },
  history: { title: 'History', icon: 'list', link: { to: '/history' }, also: ['/runs'] },
  storage: {
    title: 'Storage',
    icon: 'drum',
    link: { to: '/storage' },
    tabs: [
      { title: 'Disks', link: { to: '/storage' } },
      { title: 'Files', link: { to: '/storage/files' } },
      { title: 'Images', link: { to: '/storage/images' } },
      { title: 'Volumes', link: { to: '/storage/volumes' } },
    ],
  },
  nodes: {
    title: 'Nodes',
    icon: 'units',
    link: { to: '/nodes' },
    tabs: [
      { title: 'Overview', link: { to: '/nodes' } },
      { title: 'Platform', link: { to: '/nodes/platform' } },
      { title: 'Services', link: { to: '/nodes/services' } },
      { title: 'Security', link: { to: '/nodes/security' } },
      { title: 'System', link: { to: '/nodes/system' } },
      { title: 'Log', link: { to: '/nodes/log' } },
      { title: 'Terminal', link: { to: '/nodes/terminal' } },
    ],
  },
  settings: { title: 'Settings', icon: 'sliders', link: { to: '/settings' } },
} satisfies Record<string, Entry>

export type EntryName = keyof typeof entries

/** The entries that belong together are next to each other in the menu. */
export const groups: EntryName[][] = [
  ['overview', 'apps', 'network', 'people', 'secrets'],
  ['security', 'backups', 'automation', 'history'],
  ['storage', 'nodes'],
]

const names = Object.keys(entries) as EntryName[]

/** Returns the entry that the page of an address belongs to. */
export function entryOf(pathname: string): EntryName | undefined {
  const isBelow = (start: string) => pathname === start || pathname.startsWith(`${start}/`)
  return names.find((name) => {
    const { link, also = [] }: Entry = entries[name]
    return isBelow(link.to ?? '') || also.some(isBelow)
  })
}

/** The parts of an entry, if it has any. */
export const tabsOf = (name: EntryName): Tab[] => (entries[name] as Entry).tabs ?? []
