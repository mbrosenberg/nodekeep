/** Something that a path comes from, goes through, or leads to. */
export interface Stop {
  key: string
  title: string
  text?: string
  /** Whether the text is an address. */
  mono?: boolean
}

export interface PathColumn {
  title: string
  stops: Stop[]
}

/** Two stops next to each other, by their keys. */
export type Step = readonly [from: string, to: string]

interface Placed {
  /** In which row each stop is, by its key. */
  rows: [Map<string, number>, Map<string, number>, Map<string, number>]
  height: number
}

/**
 * Finds a row for each stop, so that as many lines as possible are straight. Each stop in the middle
 * has a block of rows: what comes from the left stands there at its first one, and what it leads to at
 * its last one. What has no path comes at the end.
 */
export function placeStops([left, middle, right]: readonly [PathColumn, PathColumn, PathColumn], into: readonly Step[], out: readonly Step[]): Placed {
  const rows: Placed['rows'] = [new Map(), new Map(), new Map()]
  const placeOf = (key: string, steps: readonly Step[], side: 0 | 1) => {
    const at = middle.stops.map((stop, index) => (steps.some((step) => step[side] === key && step[1 - side] === stop.key) ? index : -1)).filter((index) => index >= 0)
    return side === 0 ? at[0] : at.at(-1)
  }
  let height = 0
  for (const [index, stop] of [...middle.stops, undefined].entries()) {
    const key = stop?.key
    const isHere = (at?: number) => (key === undefined ? at === undefined : at === index)
    const before = left.stops.filter((stop) => isHere(placeOf(stop.key, into, 0)))
    const after = right.stops.filter((stop) => isHere(placeOf(stop.key, out, 1)))
    if (key !== undefined) rows[1].set(key, height)
    before.forEach((stop, at) => rows[0].set(stop.key, height + at))
    after.forEach((stop, at) => rows[2].set(stop.key, height + at))
    height += Math.max(key === undefined ? 0 : 1, before.length, after.length)
  }
  return { rows, height }
}
