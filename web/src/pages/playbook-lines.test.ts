import { expect, test } from 'vitest'
import { linesOf, newerLines } from './playbook-lines'

test('numbers the lines, without one for the last line break', () => expect(linesOf('a\n\nb\n')).toEqual([{ number: 1, text: 'a' }, { number: 2, text: '' }, { number: 3, text: 'b' }]))

test('marks what is new and what is gone, and where lines are left out', () => {
  const lines = newerLines([
    { before: 4, after: 4, text: 'same' },
    { before: 5, after: 0, text: 'gone' },
    { before: 0, after: 5, text: 'new' },
    { before: 6, after: 6, text: 'same' },
    { before: 20, after: 20, text: 'far away' },
  ])
  expect(lines.map(({ number, mark, gap }) => [number, mark, gap])).toEqual([[4, undefined, false], [5, 'removed', false], [5, 'added', false], [6, undefined, false], [20, undefined, true]])
})
