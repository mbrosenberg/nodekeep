import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { ScanTargetSchema, Severity, TargetKind } from '../gen/nodekeep/v1/security_pb'
import { type Facts, fits, isIn, readFilter } from './security-filter'

const node = create(ScanTargetSchema, { id: '@node', title: 'pi', kind: TargetKind.NODE })
const photos = create(ScanTargetSchema, { id: 'photos:2', title: 'Photos', kind: TargetKind.APP, workloads: ['photos'], containers: ['photos-web'] })

test('finds what is in a place', () => {
  const places = [undefined, 'node', 'apps', 'platform', 'app/photos', 'app/recipes', 'container/photos-web', 'container/photos']
  expect(places.filter((where) => isIn(where, photos))).toEqual([undefined, 'apps', 'app/photos', 'container/photos-web'])
  expect(places.filter((where) => isIn(where, node))).toEqual([undefined, 'node'])
})

test('needs all that somebody has chosen', () => {
  const facts: Facts = { targets: [photos], severities: [Severity.HIGH], traits: { patch: true }, words: ['CVE-2099-0101', 'openssl', undefined, 'Photos'] }
  expect(fits({}, facts)).toBe(true)
  expect(fits({ where: 'apps', only: 'patch', text: 'photos OpenSSL' }, facts)).toBe(true)
  expect(fits({ where: 'node', only: 'patch' }, facts)).toBe(false)
  expect(fits({ where: 'apps', only: 'internet' }, facts)).toBe(false)
  expect(fits({ text: 'photos sudo' }, facts)).toBe(false)
})

test('ignores what makes no sense in the address', () => {
  expect(readFilter({ where: 'node', severity: 4, only: 'patch', text: 2099 })).toEqual({ where: 'node', severity: Severity.CRITICAL, only: 'patch', text: '2099' })
  expect(readFilter({ where: 1, severity: 'high', only: 'toString', text: '' })).toEqual({})
})
