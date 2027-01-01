import { expect, test } from 'vitest'
import type { Entry } from '../areas/area'
import { entries, entryOf, groups, tabsOf, type EntryName } from './sections'

test('each page belongs to one entry of the menu', () => {
  expect(groups.flat()).toHaveLength(11)
  expect(entryOf('/')).toBe('overview')
  expect(entryOf('/apps/photos/logs')).toBe('apps')
  expect(entryOf('/add-app')).toBe('apps')
  expect(entryOf('/network/firewall/rule')).toBe('network')
  expect(entryOf('/people/add')).toBe('people')
  expect(entryOf('/history')).toBe('history')
  expect(entryOf('/storage/files/text')).toBe('storage')
  expect(entryOf('/settings/email')).toBe('settings')
  expect(entryOf('/appsy')).toBeUndefined()
})

test('the first tab has the address of its entry, and the others are below it', () => {
  for (const name of Object.keys(entries) as EntryName[]) {
    const tabs = tabsOf(name)
    const { link }: Entry = entries[name]
    if (tabs.length > 0) expect(tabs[0]?.link.to).toBe(link.to)
    for (const tab of tabs) expect(entryOf(tab.link.to ?? '')).toBe(name)
  }
})
