import { sum } from './format'

export interface Field<T> {
  item: T
  left: number
  top: number
  width: number
  height: number
}

/**
 * Divides an area into fields as large as the sizes say, and as square as possible: a row
 * along the shorter side grows as long as that makes its fields less narrow.
 */
export function fieldsOf<T extends { size: number }>(items: T[], width: number, height: number): Field<T>[] {
  const total = sum(items.map(({ size }) => size))
  const rest = items.map((item) => ({ item, area: (item.size / total) * width * height })).sort((a, b) => b.area - a.area)
  const fields: Field<T>[] = []
  let [left, top] = [0, 0]
  while (rest.length > 0) {
    const side = Math.min(width, height)
    const sumOf = (length: number) => sum(rest.slice(0, length).map(({ area }) => area))
    const narrowest = (length: number) => {
      const depth = sumOf(length) / side
      return Math.max(...rest.slice(0, length).map(({ area }) => Math.max((depth * depth) / area, area / (depth * depth))))
    }
    let length = 1
    while (length < rest.length && narrowest(length + 1) <= narrowest(length)) length++
    const depth = sumOf(length) / side
    const beside = width >= height
    let along = 0
    for (const { item, area } of rest.splice(0, length)) {
      const share = area / depth
      fields.push(beside ? { item, left, top: top + along, width: depth, height: share } : { item, left: left + along, top, width: share, height: depth })
      along += share
    }
    if (beside) {
      left += depth
      width -= depth
    } else {
      top += depth
      height -= depth
    }
  }
  return fields
}
