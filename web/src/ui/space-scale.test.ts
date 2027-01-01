import { expect, test } from 'vitest'
import { ticksOf } from './space-scale'

const gigabyte = 1024 ** 3
const numbersOf = (total: number) => ticksOf(total).flatMap(({ text }) => text ?? [])

test('a scale has a few round numbers, and ticks between them', () => {
  expect(numbersOf(13.5 * gigabyte)).toEqual(['0', '5 GB', '10 GB'])
  expect(ticksOf(13.5 * gigabyte)).toHaveLength(14)
  expect(numbersOf(238 * gigabyte)).toEqual(['0', '50 GB', '100 GB', '150 GB', '200 GB'])
  expect(numbersOf(1.5 * gigabyte)).toEqual(['0', '1 GB'])
  expect(numbersOf(4.2 * gigabyte)).toEqual(['0', '1 GB', '2 GB', '3 GB', '4 GB'])
})

test('no tick is after the end', () => {
  for (const total of [1, 999, 1000, 5000, 7.3 * gigabyte, 999 * gigabyte, 40_000 * gigabyte]) {
    const ticks = ticksOf(total)
    expect(ticks.every(({ at }) => at >= 0 && at <= 1)).toBe(true)
    expect(ticks.length).toBeLessThan(31)
  }
})

test('a scale of nothing has no ticks', () => expect(ticksOf(0)).toEqual([]))
