import { expect, test } from 'vitest'
import { evenTop } from './even-top'

test('finds a top that is round, and has a whole half', () => {
  expect([0, 1, 3, 9, 11, 13, 17, 170, 1000, 1601].map(evenTop)).toEqual([2, 2, 4, 10, 12, 16, 20, 200, 1000, 2000])
})
