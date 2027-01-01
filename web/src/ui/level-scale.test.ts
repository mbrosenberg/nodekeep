import { expect, test } from 'vitest'
import { memoryScale, shareScale, ticksOf } from './level-scale'

const labels = (scale: { label: string }[]) => scale.map(({ label }) => label).join(' ')
const megabyte = 1024 * 1024
const day = 86_400_000
const now = new Date(2026, 11, 31, 14, 42).getTime()
const ticks = (days: number, width: number) => ticksOf(now - days * day, now, width).map(({ label }) => label)

test('the scale goes up to all of a core, and to more only if there is more', () => {
  expect(labels(shareScale(3))).toBe('0 50 100')
  expect(labels(shareScale(130))).toBe('0 100 200')
})

test('the scale of memory ends at the limit, or at the next round value', () => {
  expect(labels(memoryScale(312 * megabyte, 512 * megabyte))).toBe('0 256 512')
  expect(labels(memoryScale(312 * megabyte))).toBe('0 256 512')
  expect(labels(memoryScale(700 * megabyte))).toBe('0 0.5 1')
  expect(labels(memoryScale(0))).toBe('0 0.5 1')
  // What is above its limit, because that is new, still has a place.
  expect(memoryScale(600 * megabyte, 512 * megabyte).at(-1)?.value).toBe(1024 * megabyte)
})

test('a day has hours, and a longer time has days', () => {
  expect(ticks(1, 468)).toEqual(['18:00', '00:00', '06:00', '12:00'])
  expect(ticks(7, 468)).toEqual(['25 Dec', '26 Dec', '27 Dec', '28 Dec', '29 Dec', '30 Dec', '31 Dec'])
  expect(ticks(30, 290)).toEqual(['7 Dec', '13 Dec', '19 Dec', '25 Dec'])
})
