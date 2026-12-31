import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { bytes, count, dayOf, duration, nameOf, part, roughly } from './format'

test('days', () => {
  const now = new Date(2026, 5, 15, 12)
  const at = (day: number, year = 2026) => dayOf(timestampFromDate(new Date(year, 5, day, 23, 59)), now)
  expect([at(15), at(14), at(16), at(1), at(1, 2025)]).toEqual(['Today', 'Yesterday', 'Tomorrow', '1 June', '1 June 2025'])
})

test('durations', () => {
  expect([0, 1400, 61_000, 3_660_000].map(duration)).toEqual(['0 s', '1 s', '1 min 1 s', '1 h 1 min'])
})

test('sizes', () => {
  expect([0, 999, 1536, 188 * 1024 * 1024, 5n * 1024n ** 3n].map(bytes)).toEqual(['0 B', '999 B', '1.5 KB', '188 MB', '5.0 GB'])
})

test('parts of a size', () => {
  expect([part(152 * 1024 ** 3, 238 * 1024 ** 3), part(512 * 1024 ** 2, 238 * 1024 ** 3), part(0, 0)]).toEqual(['152 of 238 GB', '512 MB of 238 GB', '0 of 0 B'])
})

test('counts', () => {
  expect([count(1, 'line'), count(2, 'line'), count(0, 'vulnerability', 'vulnerabilities')]).toEqual(['1 line', '2 lines', '0 vulnerabilities'])
})

test('names of actors', () => {
  expect([nameOf('alex@example.com (3f1c)'), nameOf('root'), nameOf('Schedule')]).toEqual(['alex@example.com', 'root', 'Schedule'])
})

test('says roughly how long something takes', () => {
  expect([20_000, 1_620_000, 3_720_000].map(roughly)).toEqual(['less than a minute', '27 min', '1 h 2 min'])
})
