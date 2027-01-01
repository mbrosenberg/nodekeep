import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { PatchKind, PatchSchema, ScanTargetSchema, VulnerabilitySchema } from '../gen/nodekeep/v1/security_pb'
import { riskSegments, riskSentence, riskSteps } from './risk-steps'

const node = (title: string, others: MessageInitShape<typeof PatchSchema> = {}) => create(PatchSchema, { id: `node/${title}`, title, target: '@node', kind: PatchKind.PACKAGE, harmless: true, low: 1, ...others })
const photos = create(PatchSchema, { id: 'image/photos', title: 'Photos', to: '2.4.1', target: 'photos', kind: PatchKind.VERSION, harmless: true, critical: 1, remainingRisk: 21 })
const zlib = create(PatchSchema, { id: 'package/photos/zlib', title: 'zlib', target: 'photos', kind: PatchKind.IMAGE_PACKAGE, harmless: true, medium: 1 })
const found = (target: string, risk: number, patchId = '') => create(VulnerabilitySchema, { id: `CVE-2099-${risk}`, target, risk, patchId })

const known = {
  targets: [create(ScanTargetSchema, { id: '@node' }), create(ScanTargetSchema, { id: 'photos', update: photos })],
  patches: [photos, zlib, node('openssl'), node('sudo'), node('glibc'), node('tzdata', { harmless: false, low: 0 })],
  vulnerabilities: [found('photos', 78, photos.id), found('@node', 42, 'node/openssl'), found('@node', 31, 'node/sudo'), found('@node', 24, 'node/openssl'), found('@node', 22, 'node/glibc'), found('photos', 21, zlib.id), found('@node', 12)],
}

const textsOf = (data: typeof known, risk: number) => riskSegments(data, risk).map(({ title, size }) => `${title} ${size}`)

test('takes the patch against the worst first, until one has none', () => {
  // The newer image comes in place of the patch for zlib in the older one.
  expect(riskSteps(known).map(({ patch, from, to }) => [patch.title, from, to])).toEqual([['Photos', 78, 42], ['openssl', 42, 31], ['sudo', 31, 22], ['glibc', 22, 21]])
})

test('ends where the agent does', () => {
  const some = (vulnerabilities: (typeof known)['vulnerabilities']) => riskSteps({ ...known, vulnerabilities }).at(-1)?.to
  expect(some([found('@node', 42, 'node/openssl'), found('@node', 42)])).toBe(42)
  expect(some([found('@node', 42, 'node/openssl')])).toBe(0)
  expect(some([found('@node', 42, 'node/tzdata')])).toBeUndefined()
  expect(some([found('photos', 30, zlib.id), found('@node', 12)])).toBe(21)
})

test('names what takes away much, and counts the others', () => {
  expect(textsOf(known, 78)).toEqual(['No patch yet 21', 'glibc 1', 'sudo 9', 'openssl 11', 'Photos 2.4.1 36'])
  const more = { ...known, patches: [...known.patches, node('wget')] }
  expect(textsOf(more, 78)).toEqual(['No patch yet 21', '2 more 1', 'sudo 9', 'openssl 11', 'Photos 2.4.1 36'])
  expect(riskSentence(riskSegments(more, 78), 78)).toBe('Risk 78. 21 stays. Photos 2.4.1: 36 less. openssl: 11 less. sudo: 9 less. 2 more: 1 less.')
})

test('shows a risk that no patch lowers as one part', () => {
  const none = { ...known, vulnerabilities: [found('@node', 42)] }
  expect(riskSegments(none, 42)).toEqual([{ title: undefined, text: undefined, size: 42, bg: 'bg-yellow' }])
  expect(riskSentence(riskSegments(none, 42), 42)).toBe('Risk 42. No patch takes anything away.')
  // What patches take away can be seen, even if the risk is low.
  expect(riskSegments({ ...known, vulnerabilities: [found('@node', 20, 'node/sudo')] }, 20)).toMatchObject([{ size: 0 }, { title: 'sudo', size: 20, bg: 'bg-bone-1' }])
})
