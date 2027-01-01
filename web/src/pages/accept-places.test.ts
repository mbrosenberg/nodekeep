import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { VulnerabilitySchema } from '../gen/nodekeep/v1/security_pb'
import { inPlaces } from './accept-places'

const entry = (id: string, target: string, pkg = 'openssl') => create(VulnerabilitySchema, { id, title: id, target, package: pkg })

test('accepts each vulnerability only in the places that somebody means', () => {
  const all = [entry('CVE-1', 'photos'), entry('CVE-1', 'photos', 'libssl'), entry('CVE-1', '@node'), entry('CVE-2', '@node'), entry('CVE-3', 'photos')]
  expect(inPlaces(all, ['CVE-1', 'CVE-2'], () => true)).toMatchObject([{ id: 'CVE-1', targets: ['photos', '@node'] }, { id: 'CVE-2', targets: ['@node'] }])
  expect(inPlaces(all, ['CVE-1', 'CVE-2'], (target) => target === 'photos')).toMatchObject([{ id: 'CVE-1', targets: ['photos'] }])
})
