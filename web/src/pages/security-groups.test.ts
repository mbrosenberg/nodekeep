import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { PatchKind, PatchSchema, Severity, VulnerabilitySchema } from '../gen/nodekeep/v1/security_pb'
import { cvesOf, packagesOf } from './security-groups'

const update = create(PatchSchema, { id: 'image/photos', kind: PatchKind.VERSION })
const zlib = create(PatchSchema, { id: 'package/photos/zlib', kind: PatchKind.IMAGE_PACKAGE })
const patches = new Map([update, zlib].map((patch) => [patch.id, patch]))
const items = [
  create(VulnerabilitySchema, { id: 'CVE-2099-0001', target: 'photos', package: 'zlib', severity: Severity.HIGH, risk: 60, patchId: update.id }),
  create(VulnerabilitySchema, { id: 'CVE-2099-0002', target: 'photos', package: 'zlib', severity: Severity.UNSPECIFIED, risk: 40, patchId: zlib.id }),
  create(VulnerabilitySchema, { id: 'CVE-2099-0001', target: '@node', package: 'zlib1g', severity: Severity.HIGH, risk: 30 }),
]

test('lists a vulnerability once, with all its places', () => {
  const [first, second, ...others] = cvesOf(items, patches)
  expect(first).toMatchObject({ id: 'CVE-2099-0001', targets: ['photos', '@node'], packages: ['zlib', 'zlib1g'], patches: [update] })
  expect(first?.worst.risk).toBe(60)
  expect(second?.targets).toEqual(['photos'])
  expect(others).toEqual([])
})

test('counts what a package has, and tells its patch from a new image', () => {
  expect(packagesOf(items.slice(0, 2), patches)).toMatchObject([{ name: 'zlib', numbers: { critical: 0, high: 1, medium: 0, low: 1 }, patch: zlib, update }])
})
