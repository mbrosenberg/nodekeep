import { expect, test } from 'vitest'
import { fieldsOf } from './tree-map-fields'

test('fills the whole area, with fields as large as they should be', () => {
  const sizes = [6, 6, 4, 3, 2, 2, 1]
  const fields = fieldsOf(sizes.map((size) => ({ size })), 600, 400)
  expect(fields).toHaveLength(sizes.length)
  for (const { item, left, top, width, height } of fields) {
    expect(width * height).toBeCloseTo((item.size / 24) * 240_000)
    expect(Math.max(width / height, height / width)).toBeLessThan(3)
    expect(left).toBeGreaterThanOrEqual(0)
    expect(top).toBeGreaterThanOrEqual(0)
    expect(left + width).toBeLessThanOrEqual(600.001)
    expect(top + height).toBeLessThanOrEqual(400.001)
  }
})

test('has no field without a place', () => {
  expect(fieldsOf([], 600, 400)).toEqual([])
})
