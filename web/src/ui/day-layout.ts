/** A point of a curve: a time in milliseconds, and a value. */
export type At = readonly [time: number, value: number]

/** Something that has happened, with the space that its label needs in pixels. */
export interface Labeled {
  key: string
  time: number
  width: number
  /** Who gets a place first: the lower, the earlier. */
  rank: number
}

/** Where a label stands: in which row above the picture, from the lowest one, and on which side of its line. */
export interface LabelPlace {
  row: number
  side: 'left' | 'right'
}

interface Space {
  from: number
  to: number
  /** In pixels. */
  width: number
  rows: number
  /** What something else takes at the left, above the lowest row. */
  taken: number
}

/** The space between two labels, and between a label and a line that passes it. */
const gap = 10

/** How many places are looked at before a label is given up. */
const patience = 600

interface Placed extends LabelPlace {
  key: string
  x: number
  start: number
  end: number
}

/** Whether two labels do not meet, and no line passes through a label below its own. */
const fits = (a: Placed, b: Placed) => {
  if (a.row === b.row) return a.end + gap <= b.start || b.end + gap <= a.start
  const [upper, lower] = a.row > b.row ? [a, b] : [b, a]
  return upper.x + gap <= lower.start || upper.x - gap >= lower.end
}

/**
 * Gives each label a place, from the oldest to the newest one. A label begins at its line, or ends there if
 * the next one is too near. Returns nothing if there are not enough places.
 */
function placeAll(labels: readonly Labeled[], { from, to, width, rows, taken }: Space) {
  const xOf = (time: number) => ((time - from) / (to - from)) * width
  let looked = 0
  const placeFrom = (index: number, placed: Placed[]): Placed[] | undefined => {
    const label = labels[index]
    if (!label) return placed
    const { key, time, width: needed } = label
    const x = xOf(time)
    const next = labels[index + 1]
    const isFree = x + needed <= (next ? xOf(next.time) - gap : width)
    for (let row = 0; row < rows; row++) {
      for (const side of isFree ? (['right', 'left'] as const) : (['left', 'right'] as const)) {
        const place = { key, row, side, x, start: side === 'left' ? x - needed : x, end: side === 'left' ? x : x + needed }
        if (place.start < (row > 0 ? taken : 0) || place.end > width || !placed.every((other) => fits(place, other))) continue
        if (++looked > patience) return
        const all = placeFrom(index + 1, [...placed, place])
        if (all) return all
      }
    }
    return
  }
  const placed = placeFrom(0, [])
  return placed && new Map<string, LabelPlace>(placed.map(({ key, row, side }) => [key, { row, side }]))
}

/**
 * Says where the labels of what has happened stand, so that none of them touches another one or its line.
 * If there are too many of them, those with the highest rank stay without a label, and the older ones of the same rank.
 */
export function placesOf(labels: readonly Labeled[], space: Space): ReadonlyMap<string, LabelPlace> {
  const byTime = (a: Labeled, b: Labeled) => a.time - b.time
  let chosen: Labeled[] = []
  let places: ReadonlyMap<string, LabelPlace> = new Map()
  for (const label of labels.toSorted((a, b) => a.rank - b.rank || b.time - a.time)) {
    const more = [...chosen, label].sort(byTime)
    const found = placeAll(more, space)
    if (found) [chosen, places] = [more, found]
  }
  return places
}

/** The mean of the values of each interval, so that the line is calm. */
export function calm(points: readonly At[], interval: number): At[] {
  const all = new Map<number, At[]>()
  for (const point of points) {
    const key = Math.floor(point[0] / interval)
    all.set(key, [...(all.get(key) ?? []), point])
  }
  const mean = (values: number[]) => values.reduce((sum, value) => sum + value, 0) / values.length
  return [...all.values()].map((group) => [mean(group.map(([time]) => time)), mean(group.map(([, value]) => value))])
}

/** Takes the points apart where nobody has measured for a while, such as while the node was off. */
export function pieces(points: readonly At[], longest: number): At[][] {
  const all: At[][] = []
  for (const point of points) {
    const last = all.at(-1)
    const before = last?.at(-1)
    if (last && before && point[0] - before[0] <= longest) last.push(point)
    else all.push([point])
  }
  return all
}

/** The value of a curve at a time, or nothing where there is none. */
export function valueAt(pieces: readonly (readonly At[])[], time: number): number | undefined {
  for (const piece of pieces) {
    const index = piece.findIndex(([at]) => at >= time)
    const [before, after] = [piece[index - 1], piece[index]]
    if (after && after[0] === time) return after[1]
    if (before && after) return before[1] + ((after[1] - before[1]) * (time - before[0])) / (after[0] - before[0])
  }
  return undefined
}

/**
 * Draws a smooth line through points. It never rises above a peak or falls below a valley, because its slope
 * at each point is none there, and limited by both neighbours elsewhere.
 */
export function smooth(points: readonly At[]): string {
  const [first] = points
  if (!first) return ''
  const write = (...values: number[]) => values.map((value) => value.toFixed(1)).join(' ')
  const rises = points.slice(1).map(([x, y], index) => (y - (points[index]?.[1] ?? y)) / (x - (points[index]?.[0] ?? 0)))
  const slopes = points.map((_, index) => {
    const [before = 0, after = 0] = [rises[index - 1] ?? rises[index], rises[index] ?? rises[index - 1]]
    return before * after <= 0 ? 0 : (2 * before * after) / (before + after)
  })
  const parts = points.slice(1).map(([x, y], index) => {
    const [fromX, fromY] = points[index] ?? first
    const third = (x - fromX) / 3
    return `C${write(fromX + third, fromY + third * (slopes[index] ?? 0), x - third, y - third * (slopes[index + 1] ?? 0), x, y)}`
  })
  return `M${write(...first)}${parts.join('')}`
}

/** The hours of a day that stand below the picture. */
export function hoursOf(from: number, to: number): number[] {
  const hours: number[] = []
  const start = new Date(from)
  for (let at = new Date(start.getFullYear(), start.getMonth(), start.getDate()); at.getTime() <= to; at = new Date(at.getFullYear(), at.getMonth(), at.getDate(), at.getHours() + 6)) {
    if (at.getTime() >= from) hours.push(at.getTime())
  }
  return hours
}
