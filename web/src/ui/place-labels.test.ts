import { expect, test } from 'vitest'
import { placeLabels } from './place-labels'

const levels = (...items: [from: number, to: number, width: number][]) => placeLabels(items.map(([from, to, width]) => ({ from, to, width })), 300).map((place) => place && [place.level, place.left])

test('names stand right above what they name, as long as they have space', () => {
  expect(levels([0, 100, 60], [100, 200, 60], [200, 290, 60])).toEqual([[0, 0], [0, 100], [0, 200]])
})

test('a name without space goes above the next one', () => {
  expect(levels([0, 97, 60], [100, 103, 50], [105, 200, 60])).toEqual([[0, 0], [1, 100], [0, 105]])
})

test('a name at the end turns to the other side, above the part before it', () => {
  expect(levels([200, 280, 50], [285, 295, 50])).toEqual([[0, 200], [1, 245]])
  // A moment has no part before it.
  expect(levels([290, 290, 50])).toEqual([[0, 240]])
})

test('no line goes through another name', () => {
  // The first name has no space beside the second one, and its line at 60 would go through a name that ends there.
  const [first, second] = placeLabels([{ from: 60, to: 60, width: 100 }, { from: 100, to: 100, width: 190 }], 300)
  expect(second?.level).toBe(0)
  expect(first?.level).toBe(1)
  expect(first?.line).toBeLessThan(second?.left ?? 0)
})

test('what has no space at all has no place', () => {
  expect(levels([10, 20, 400])).toEqual([undefined])
  // Three names above each other are enough.
  expect(levels(...Array.from({ length: 5 }, (_, index): [number, number, number] => [index * 10, index * 10, 200])).filter(Boolean)).toHaveLength(3)
})
