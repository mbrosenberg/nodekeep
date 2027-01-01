import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { AcceptedVulnerabilitySchema, PatchKind, PatchSchema, ScanTargetSchema, TargetKind } from '../gen/nodekeep/v1/security_pb'
import { acceptedText, patchTextOf, someOf } from './patch-texts'

const target = (others: MessageInitShape<typeof ScanTargetSchema> = {}) => create(ScanTargetSchema, { kind: TargetKind.APP, scanTime: timestampFromMs(0), risk: 78, patchedRisk: 21, high: 2, low: 1, ...others })
const patch = (others: MessageInitShape<typeof PatchSchema> = {}) => create(PatchSchema, { title: 'Photos', to: '2.4.1', kind: PatchKind.VERSION, harmless: true, high: 2, ...others })
const openssl = patch({ title: 'openssl', kind: PatchKind.PACKAGE, high: 1 })

test.each([
  ['a patch that closes some', target(), [patch()], 'Photos 2.4.1 closes 2 of 3', 'Its risk goes to 21'],
  ['a patch that closes the only one', target({ high: 1, low: 0 }), [patch({ high: 1 })], 'Photos 2.4.1 closes it', undefined],
  ['several patches', target(), [openssl, patch({ title: 'sudo', kind: PatchKind.PACKAGE, high: 1, low: 1 })], '2 patches close all 3', 'openssl and sudo'],
  ['a doubt', target(), [patch({ harmless: false, doubt: 'x' })], 'Photos 2.4.1 closes 2 of 3', 'It may be from somebody else'],
  ['a new first number', target(), [patch({ harmless: false, major: true })], 'Photos 2.4.1 closes 2 of 3', 'It has a new first number'],
  ['a version that closes nothing', target(), [patch({ harmless: false, high: 0 })], 'No patch yet', 'Photos 2.4.1 is only newer'],
  ['no patch', target(), [], 'No patch yet', 'Nodekeep looks every day'],
  ['a container that nobody manages', target({ kind: TargetKind.CONTAINER }), [], 'Nobody patches it', 'Nodekeep patches what it manages'],
  ['no vulnerability', target({ high: 0, low: 0 }), [], 'Nothing to close', undefined],
  ['a failed scan', target({ scanTime: undefined, problem: 'x' }), [], 'Not scanned yet', 'The last scan has failed'],
])('says what there is to do for %s', (_, place, patches, text, note) => {
  const shown = patchTextOf(place, patches)
  expect([shown.text, shown.note]).toEqual([text, note])
})

test('names some, and not one less than all', () => {
  expect(someOf(['a', 'b', 'c', 'd'])).toBe('a, b, c and d')
  expect(someOf(['a', 'b', 'c', 'd', 'e'])).toBe('a, b, c and 2 more')
})

test('says until when CVEs are accepted', () => {
  const accepted = (id: string, day: number, target = 'photos') => create(AcceptedVulnerabilitySchema, { id, target, untilTime: timestampFromMs(new Date(2099, 0, day, 23, 59).getTime()) })
  expect(acceptedText([accepted('CVE-1', 31)])).toEqual({ count: 1, text: 'is accepted until 31 January.' })
  // One that is accepted in two places is still one.
  expect(acceptedText([accepted('CVE-1', 31), accepted('CVE-1', 31, 'wiki'), accepted('CVE-2', 31)])).toEqual({ count: 2, text: 'are accepted until 31 January.' })
  expect(acceptedText([accepted('CVE-1', 31), accepted('CVE-2', 12)])).toEqual({ count: 2, text: 'are accepted, the first until 12 January.' })
})
