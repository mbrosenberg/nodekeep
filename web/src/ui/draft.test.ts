import { createMemoryHistory } from '@tanstack/react-router'
import { beforeEach, expect, test } from 'vitest'
import { changesOf, forgetEntries, keepChanges } from './draft'
import { rememberPages } from './way-back'

beforeEach(() => forgetEntries(() => true))

function open(...pages: string[]) {
  const history = createMemoryHistory({ initialEntries: ['/firewall'] })
  rememberPages(history)
  pages.forEach((page) => history.push(page))
  return history
}

test('keeps the changes of a form while the user is on another page', () => {
  const history = open('/firewall/rule')
  keepChanges(1, 'rule', { title: 'Printer' })
  keepChanges(1, 'rule', { ports: '9100' })
  history.push('/runs/1')
  history.back()
  expect(changesOf(1, 'rule')).toEqual({ title: 'Printer', ports: '9100' })
  expect(changesOf(1, 'other')).toEqual({})
  expect(changesOf(0, 'rule')).toEqual({})
})

test('forgets the changes when the form is opened anew', () => {
  const history = open('/firewall/rule')
  keepChanges(1, 'rule', { title: 'Printer' })
  history.back()
  history.push('/firewall/rule')
  expect(changesOf(1, 'rule')).toEqual({})
})

test('keeps the changes when only the filter of a page changes', () => {
  const history = open('/security/cves')
  keepChanges(1, 'accept', { reason: 'Not reachable' })
  history.replace('/security/cves?text=ssl')
  expect(changesOf(1, 'accept')).toEqual({ reason: 'Not reachable' })
  history.replace('/security')
  expect(changesOf(1, 'accept')).toEqual({})
})
