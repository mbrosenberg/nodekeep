import { create } from '@bufbuild/protobuf'
import { createMemoryHistory } from '@tanstack/react-router'
import { beforeEach, expect, test } from 'vitest'
import { RunSchema } from '../gen/nodekeep/v1/change_pb'
import { draftOf, failureOf, forgetEntries, forgetSaved, isSavedBy, keepChanges, keepFailure, markSaved, moveSaved } from './draft'
import { rememberPages } from './way-back'

const start = { title: '', ports: '', route: { access: 'everyone', port: '80' } }

beforeEach(() => forgetEntries(() => true))

function open(...pages: string[]) {
  const history = createMemoryHistory({ initialEntries: ['/network/firewall'] })
  rememberPages(history)
  pages.forEach((page) => history.push(page))
  return history
}

test('keeps the changes of a form while the user is on another page', () => {
  const history = open('/network/firewall/rule')
  keepChanges(1, 'rule', start, { title: 'Printer' })
  keepChanges(1, 'rule', start, { ports: '9100' })
  history.push('/runs/1')
  history.back()
  expect(draftOf(1, 'rule', start)).toEqual({ ...start, title: 'Printer', ports: '9100' })
  expect(draftOf(1, 'other', start)).toEqual(start)
  expect(draftOf(0, 'rule', start)).toEqual(start)
})

test('forgets the changes when the form is opened anew', () => {
  const history = open('/network/firewall/rule')
  keepChanges(1, 'rule', start, { title: 'Printer' })
  history.back()
  history.push('/network/firewall/rule')
  expect(draftOf(1, 'rule', start)).toEqual(start)
})

test('keeps the changes when only the filter of a page changes', () => {
  const history = open('/security/cves')
  keepChanges(1, 'accept', start, { title: 'Not reachable' })
  history.replace('/security/cves?text=ssl')
  expect(draftOf(1, 'accept', start).title).toBe('Not reachable')
  history.replace('/security')
  expect(draftOf(1, 'accept', start)).toEqual(start)
})

test('begins with what somebody else has saved in the meantime', () => {
  keepChanges(1, 'address', start, { title: 'Photos', route: { access: 'everyone', port: '8080' } })
  const newer = { ...start, route: { access: 'groups', port: '80' } }
  expect(draftOf(1, 'address', newer)).toEqual({ ...newer, title: 'Photos' })
})

test('does not count a field that somebody has changed back', () => {
  keepChanges(1, 'address', start, { route: { access: 'groups', port: '80' } })
  keepChanges(1, 'address', start, { route: { access: 'everyone', port: '80' } })
  const newer = { ...start, route: { access: 'groups', port: '80' } }
  expect(draftOf(1, 'address', newer)).toEqual(newer)
})

test('forgets the changes that a run has saved, but not newer ones', () => {
  keepChanges(1, 'rule', start, { title: 'Printer' })
  markSaved(1, 'rule', 'first')
  expect(isSavedBy('first')).toBe(true)
  keepChanges(1, 'rule', start, { title: 'Scanner' })
  expect(isSavedBy('first')).toBe(false)
  forgetSaved('first')
  expect(draftOf(1, 'rule', start).title).toBe('Scanner')
  markSaved(1, 'rule', 'second')
  forgetSaved('second')
  expect(draftOf(1, 'rule', start)).toEqual(start)
})

test('keeps the changes for the next try of a run', () => {
  open('/network/firewall/rule')
  keepChanges(1, 'rule', start, { title: 'Printer' })
  markSaved(1, 'rule', 'first')
  moveSaved('first', 'second')
  expect([isSavedBy('first'), isSavedBy('second')]).toEqual([false, true])
  forgetSaved('second')
  expect(draftOf(1, 'rule', start)).toEqual(start)
})

test('knows why a run could not save a form, until another one tries', () => {
  open('/network/names/resolver')
  const failed = create(RunSchema, { id: 'first' })
  // Also if nobody has changed anything in it.
  markSaved(1, 'resolver', 'first')
  keepFailure(create(RunSchema, { id: 'other' }))
  expect(failureOf(1, 'resolver')).toBeUndefined()
  keepFailure(failed)
  keepChanges(1, 'resolver', start, { title: 'Another' })
  expect(failureOf(1, 'resolver')).toBe(failed)
  markSaved(1, 'resolver', 'second')
  expect(failureOf(1, 'resolver')).toBeUndefined()
  keepFailure(create(RunSchema, { id: 'second' }))
  moveSaved('second', 'third')
  expect(failureOf(1, 'resolver')).toBeUndefined()
})
