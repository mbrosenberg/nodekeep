import { expect, test } from 'vitest'
import { calm, hoursOf, type Labeled, pieces, placesOf, smooth, valueAt } from './day-layout'

const hour = 3_600_000
const space = { from: 0, to: 24 * hour, width: 1020, rows: 3, taken: 160 }
const at = (key: string, time: number, width: number, rank = 1): Labeled => ({ key, time: time * hour, width, rank })
const read = (labels: Labeled[], given = space) => Object.fromEntries([...placesOf(labels, given)].map(([key, { row, side }]) => [key, `${row} ${side}`]))

test('labels stand next to each other, and go up where they are close', () => {
  const day = [at('secret', 6.6, 104), at('backup', 12.4, 75), at('scan', 13.05, 61), at('release', 20.6, 168, 0), at('sign-in', 22.5, 108), at('block', 23.75, 137)]
  expect(read(day)).toEqual({ secret: '0 right', backup: '0 left', scan: '0 right', release: '0 left', 'sign-in': '1 left', block: '2 left' })
})

test('no label touches another one or the line of another one', () => {
  for (let seed = 1; seed < 60; seed++) {
    const labels = Array.from({ length: 25 }, (_, index) => at(String(index), ((seed * 7919 * (index + 1)) % 2400) / 100, 50 + ((seed * (index + 3) * 31) % 120)))
    const places = placesOf(labels, space)
    const placed = labels.flatMap(({ key, time, width }) => {
      const place = places.get(key)
      const x = (time / space.to) * space.width
      return place ? [{ row: place.row, x, start: place.side === 'left' ? x - width : x, end: place.side === 'left' ? x : x + width }] : []
    })
    expect(placed.length).toBeGreaterThan(2)
    for (const label of placed) {
      expect(label.start).toBeGreaterThanOrEqual(label.row > 0 ? space.taken : 0)
      expect(label.end).toBeLessThanOrEqual(space.width)
      for (const other of placed) {
        if (other === label) continue
        if (other.row === label.row) expect(other.end <= label.start || label.end <= other.start).toBe(true)
        if (other.row > label.row) expect(other.x < label.start || other.x > label.end).toBe(true)
      }
    }
  }
})

test('with too little space, what matters most and what is new keep their labels', () => {
  expect(read([at('old', 20, 200), at('failed', 20.1, 200, 0), at('new', 20.2, 200)], { ...space, width: 300, rows: 1 })).toEqual({ failed: '0 left' })
  expect(read([at('old', 20, 200), at('new', 20.2, 200)], { ...space, width: 300, rows: 1 })).toEqual({ new: '0 left' })
})

test('a curve has a gap where nobody has measured', () => {
  const parts = pieces([[0, 1], [10, 3], [50, 5], [60, 7]], 20)
  expect(parts).toEqual([[[0, 1], [10, 3]], [[50, 5], [60, 7]]])
  expect([0, 5, 30, 55, 60, 70].map((time) => valueAt(parts, time))).toEqual([1, 2, undefined, 6, 7, undefined])
})

test('a curve is calm', () => {
  expect(calm([[0, 2], [5, 4], [10, 8]], 10)).toEqual([[2.5, 3], [10, 8]])
})

test('a smooth line does not go beyond its points', () => {
  expect(smooth([])).toBe('')
  // It is flat at the peak.
  expect(smooth([[0, 0], [3, 9], [6, 0]])).toBe('M0.0 0.0C1.0 3.0 2.0 9.0 3.0 9.0C4.0 9.0 5.0 3.0 6.0 0.0')
})

test('the hours are those of a clock', () => {
  const from = new Date(2026, 11, 29, 14, 36).getTime()
  expect(hoursOf(from, from + 24 * hour).map((time) => new Date(time).getHours())).toEqual([18, 0, 6, 12])
})

test('a label makes room for the ones after it', () => {
  const day = [at('secret', 11.1, 177), at('scan', 17.5, 142), at('release', 20.6, 168, 0), at('block', 23.75, 165)]
  expect(Object.keys(read(day))).toHaveLength(4)
})
