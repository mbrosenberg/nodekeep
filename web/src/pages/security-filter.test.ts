import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { ScanTargetSchema, Severity, TargetKind } from '../gen/nodekeep/v1/security_pb'
import { type Facts, fitsIn, isIn, placesOf, readFilter, wordsOf } from './security-filter'

const node = create(ScanTargetSchema, { id: '@node', title: 'pi', kind: TargetKind.NODE })
const photos = create(ScanTargetSchema, { id: 'photos:2', title: 'Photos', kind: TargetKind.APP, workloads: ['photos'], containers: ['photos-web'] })

test('finds what is in a place', () => {
  const places = [undefined, 'node', 'apps', 'platform', 'app/photos', 'app/recipes', 'container/photos-web', 'container/photos']
  expect(places.filter((where) => isIn(where, photos))).toEqual([undefined, 'apps', 'app/photos', 'container/photos-web'])
  expect(places.filter((where) => isIn(where, node))).toEqual([undefined, 'node'])
})

test('needs all that somebody has chosen', () => {
  const facts: Facts = { targets: [photos], severities: [Severity.HIGH], words: wordsOf('CVE-2099-0101', 'openssl', undefined, 'Photos') }
  expect(fitsIn({})(facts)).toBe(true)
  expect(fitsIn({ where: 'apps', text: 'photos OpenSSL' })(facts)).toBe(true)
  expect(fitsIn({ where: 'node' })(facts)).toBe(false)
  expect(fitsIn({ text: 'photos sudo' })(facts)).toBe(false)
})

test('still offers a place that is gone', () => {
  expect(placesOf('pi', undefined, 'app/recipes')[0]).toEqual(['', [['node', 'pi'], ['app/recipes', 'recipes']]])
  expect(placesOf('pi', undefined, 'apps')[0]).toEqual(['', [['node', 'pi']]])
})

test('ignores what makes no sense in the address', () => {
  expect(readFilter({ where: 'node', severity: 4, only: 'patch', text: 2099 })).toEqual({ where: 'node', severity: Severity.CRITICAL, only: 'patch', text: '2099' })
  expect(readFilter({ where: 1, severity: 'high', only: 'toString', text: '' })).toEqual({})
})
