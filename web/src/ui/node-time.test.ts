import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { nodeTime } from './node-time'
import { ticksIn } from './time-ticks'

const hour = 3_600_000
const now = Date.parse('2026-12-31T23:30:00Z')
beforeEach(() => void vi.useFakeTimers({ now }))
afterEach(() => void vi.useRealTimers())

test('names the days as the clock of the node has them', () => {
  // It is half past midnight on Friday there, and still Thursday here.
  const time = nodeTime('Europe/Zurich')
  const after = (hours: number) => timestampFromMs(now + hours * hour)
  expect(time.when(after(0))).toBe('today 00:30')
  expect(time.when(after(-1))).toBe('yesterday 23:30')
  expect(time.next(after(4))).toBe('today at 04:30')
  expect(time.next(after(24))).toBe('tomorrow')
  expect(time.next(after(48))).toBe('on Sunday')
  expect(time.next(after(24 * 12))).toBe('on 13 January')
})

test('puts a tick at the full hours of the node, also half an hour away', () => {
  const ticks = (zone: string) => ticksIn(now, now + 24 * hour, 6, nodeTime(zone))
  expect(ticks('Europe/Zurich').map(({ text }) => text)).toEqual(['06:00', '12:00', '18:00', '00:00'])
  expect(ticks('Asia/Kolkata').map(({ at }) => new Date(at).toISOString().slice(11, 16))).toEqual(['00:30', '06:30', '12:30', '18:30'])
})
