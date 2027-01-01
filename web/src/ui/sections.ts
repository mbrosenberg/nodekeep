import { areas } from '../areas'
import type { Entry, Tab } from '../areas/area'

/** What the menu has. Each page belongs to one entry. Most of them are an area of the product. */
export const entries = {
  ...areas,
  overview: { title: 'Overview', icon: 'gauge', link: { to: '/' } },
  history: { title: 'History', icon: 'list', link: { to: '/history' } },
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
export const tabsOf = (name: EntryName): readonly Tab[] => (entries[name] as Entry).tabs ?? []
