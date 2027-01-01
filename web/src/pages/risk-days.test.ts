import { create } from '@bufbuild/protobuf'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { SecurityDaySchema } from '../gen/nodekeep/v1/security_pb'
import { shortDay } from '../ui/format'
import { riskDays } from './risk-days'

const now = Date.now()
const ago = (days: number) => now - days * 86_400_000
const entry = (days: number, risk: number, others: { found?: string; patched?: string[] } = {}) => create(SecurityDaySchema, { time: timestampFromMs(ago(days)), risk, vulnerabilities: 2, ...others })

const causes = (...days: Parameters<typeof riskDays>[0]) => riskDays(days, 30, undefined, now).steps.map(({ event }) => event && `${event.code ?? ''}${event.text}`)

test('says why the risk is another one', () => {
  expect(causes(entry(9, 61), entry(8, 55, { patched: ['openssl', 'sudo'] }), entry(7, 40, { patched: ['openssl'] }), entry(6, 21, { patched: ['Photos 2.4.1'] }), entry(5, 42, { found: 'CVE-2099-0201' }))).toEqual([
    undefined, '2 patches applied', 'openssl patched', 'Photos 2.4.1 applied', 'CVE-2099-0201 found',
  ])
  expect(causes(entry(1, 42), entry(0, 78, { found: 'CVE-2099-0101' })).at(-1)).toBe('CVE-2099-0101 found')
})

test('says nothing where nothing has changed, or nobody knows why', () => {
  // A patch does not explain a higher risk, nor a new vulnerability a lower one.
  expect(causes(entry(4, 20, { found: 'CVE-2099-0101' }), entry(3, 20, { found: 'CVE-2099-0102', patched: ['sudo'] }), entry(2, 30, { patched: ['sudo'] }), entry(1, 20, { found: 'CVE-2099-0103' }))).toEqual([undefined, undefined, undefined, undefined])
})

test('begins with the risk that was there before', () => {
  const all = [entry(80, 10), entry(50, 20), entry(10, 30)]
  expect(riskDays(all, 30, undefined, now)).toMatchObject({ from: ago(30), to: now, steps: [{ value: 20, day: shortDay(timestampFromMs(ago(30))) }, { value: 30 }] })
  // There is no empty space before the first day that is known.
  expect(riskDays(all, 365, undefined, now)).toMatchObject({ from: ago(80), steps: [{ value: 10 }, { value: 20 }, { value: 30 }] })
  expect(riskDays([], 30, undefined, now).steps).toEqual([])
})
