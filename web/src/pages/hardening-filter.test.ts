import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { HardeningRuleSchema, HardeningState } from '../gen/nodekeep/v1/hardening_pb'
import { canFix, groupsOf, readHardeningFilter, rulesIn, stateFilters } from './hardening-filter'

const root = create(HardeningRuleSchema, { id: 'ssh-root', group: 'SSH and logins', title: 'No SSH for root', state: HardeningState.OPEN, canFix: true, lines: ['+PermitRootLogin no'] })
const keys = create(HardeningRuleSchema, { id: 'ssh-keys', group: 'SSH and logins', title: 'SSH with keys only', state: HardeningState.OPEN, problems: ['Nobody has an SSH key'] })
const mail = create(HardeningRuleSchema, { id: 'mail', group: 'Services and packages', title: 'Mail stays on the node', state: HardeningState.FULFILLED })
const wifi = create(HardeningRuleSchema, { id: 'wifi', group: 'Kernel and network', title: 'Wi-Fi is off', state: HardeningState.ACCEPTED, canFix: true, reason: 'The cable can fail.' })
const all = [root, keys, mail, wifi]

test('ignores what makes no sense in the address', () => {
  expect(readHardeningFilter({ state: 'accepted', group: 'Docker', text: 600 })).toEqual({ state: 'accepted', group: 'Docker', text: '600' })
  expect(readHardeningFilter({ state: 'toString', group: 1, text: '' })).toEqual({})
})

test('finds rules by their group, and by all that the page says about them', () => {
  expect(rulesIn(all, {})).toEqual(all)
  expect(rulesIn(all, { group: 'SSH and logins' })).toEqual([root, keys])
  expect(rulesIn(all, { text: 'permitrootlogin NO' })).toEqual([root])
  expect(rulesIn(all, { text: 'cable' })).toEqual([wifi])
  expect(rulesIn(all, { group: 'SSH and logins', text: 'cable' })).toEqual([])
})

test('shows each state on its own, and fixes only what is open', () => {
  expect(stateFilters.map(({ matches }) => all.filter(matches))).toEqual([[root, keys], [], [wifi], all])
  expect(all.filter(canFix)).toEqual([root])
})

test('counts the rules of each group', () => {
  expect(groupsOf(all)).toEqual([
    { title: 'SSH and logins', rules: 2, holding: 0, open: 2 },
    { title: 'Services and packages', rules: 1, holding: 1, open: 0 },
    { title: 'Kernel and network', rules: 1, holding: 0, open: 0 },
  ])
})
