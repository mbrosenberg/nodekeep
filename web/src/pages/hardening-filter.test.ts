import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { HardeningRuleSchema, HardeningState } from '../gen/nodekeep/v1/hardening_pb'
import { canFix, effectsOf, foldGroup, foldRule, groupsOf, type HardeningFilter, holding, isUnfolded, readHardeningFilter, rulesIn, stateFilters } from './hardening-filter'

const root = create(HardeningRuleSchema, { id: 'ssh-root', group: 'SSH and logins', title: 'No SSH for root', state: HardeningState.OPEN, canFix: true, lines: ['+PermitRootLogin no'] })
const keys = create(HardeningRuleSchema, { id: 'ssh-keys', group: 'SSH and logins', title: 'SSH with keys only', state: HardeningState.OPEN, problems: ['Nobody has an SSH key'] })
const mail = create(HardeningRuleSchema, { id: 'mail', group: 'Services and packages', title: 'Mail stays on the node', state: HardeningState.FULFILLED })
const wifi = create(HardeningRuleSchema, { id: 'wifi', group: 'Kernel and network', title: 'Wi-Fi is off', state: HardeningState.ACCEPTED, canFix: true, reason: 'The cable can fail.' })
const audit = create(HardeningRuleSchema, { id: 'audit-users', group: 'Audit log', title: 'Record changes to users', state: HardeningState.IMPOSSIBLE, problems: ['The kernel of this node has no audit log.'] })
const all = [root, keys, mail, wifi, audit]

test('ignores what makes no sense in the address', () => {
  expect(readHardeningFilter({ state: 'accepted', text: 600, open: ['Docker', 1], closed: ['Audit log'] })).toEqual({ state: 'accepted', text: '600', open: ['Docker'], closed: ['Audit log'] })
  expect(readHardeningFilter({ state: 'toString', text: '', open: 'Docker', closed: [] })).toEqual({})
})

test('finds rules by all that the page says about them', () => {
  expect(rulesIn(all, {})).toEqual(all)
  expect(rulesIn(all, { text: 'permitrootlogin NO' })).toEqual([root])
  expect(rulesIn(all, { text: 'cable' })).toEqual([wifi])
  expect(rulesIn(all, { text: 'kernel audit' })).toEqual([audit])
})

test('shows each state on its own, and fixes only what is open', () => {
  expect(stateFilters.map(({ matches }) => all.filter(matches))).toEqual([[root, keys], [], [wifi], [audit], all])
  expect(all.filter(canFix)).toEqual([root])
})

test('puts the rules in their groups', () => {
  expect(groupsOf(all)).toEqual([
    { title: 'SSH and logins', rules: [root, keys] },
    { title: 'Services and packages', rules: [mail] },
    { title: 'Kernel and network', rules: [wifi] },
    { title: 'Audit log', rules: [audit] },
  ])
})

test('counts only rules that can hold on this node', () => {
  expect(holding(all)).toEqual({ hold: 1, of: 4 })
  expect(holding([audit])).toEqual({ hold: 0, of: 0 })
})

test('begins with folded groups, and unfolds what somebody looks for', () => {
  const after = (filter: HardeningFilter, group: string) => ({ ...filter, ...foldGroup(filter, group) })
  for (const filter of [{}, { state: 'all' } as const]) {
    expect(isUnfolded(filter, 'Docker')).toBe(false)
    const unfolded = after(filter, 'Docker')
    expect([isUnfolded(unfolded, 'Docker'), isUnfolded(unfolded, 'Audit log')]).toEqual([true, false])
    expect(isUnfolded(after(unfolded, 'Docker'), 'Docker')).toBe(false)
  }
  for (const filter of [{ text: 'ssh' }, { state: 'accepted' } as const]) {
    expect(isUnfolded(filter, 'Docker')).toBe(true)
    const folded = after(filter, 'Docker')
    expect([isUnfolded(folded, 'Docker'), isUnfolded(folded, 'Audit log')]).toEqual([false, true])
    expect(isUnfolded(after(folded, 'Docker'), 'Docker')).toBe(true)
  }
})

test('keeps what was unfolded for the end of a search', () => {
  const before = { ...foldGroup({}, 'Docker') }
  const during = { ...before, text: 'ssh', ...foldGroup({ ...before, text: 'ssh' }, 'Audit log') }
  expect({ ...during, text: undefined, closed: undefined }).toEqual(before)
  expect(foldRule({ open: ['Docker'] }, 'docker-group')).toEqual({ open: ['Docker', 'docker-group'] })
  expect(foldRule({ open: ['docker-group'] }, 'docker-group')).toEqual({ open: undefined })
})

test('says once what a fix of several rules does besides', () => {
  const [mdns, web, cups] = [['Names stop.', 'Docker restarts.'], ['Docker restarts.'], []].map((effects, index) => create(HardeningRuleSchema, { title: `Rule ${index}`, effects }))
  expect(effectsOf([mdns, web, cups].filter((rule) => rule !== undefined))).toEqual([
    ['Names stop.', ['Rule 0']],
    ['Docker restarts.', ['Rule 0', 'Rule 1']],
  ])
})
