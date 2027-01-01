import { expect, test } from 'vitest'
import { partsOf } from './log-parts'

const line = (key: number, text: string, level?: 'warning') => ({ key, text, level, time: undefined })
const lines = [line(0, 'Nobody reaches port 445.', 'warning'), line(1, 'Load the rules'), line(2, 'A rule is unknown.', 'warning')]

test('takes what the user should know out of the log', () => {
  const { warnings, rest } = partsOf(lines)
  expect(warnings).toEqual(['Nobody reaches port 445.', 'A rule is unknown.'])
  expect(rest.map(({ key }) => key)).toEqual([1, 2])
})

test('does not say what a change brings that is gone again', () => {
  expect(partsOf(lines, true).warnings).toEqual(['A rule is unknown.'])
})
