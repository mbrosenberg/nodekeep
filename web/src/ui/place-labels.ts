/** Something on a scale that has a name above it, in px. */
export interface Labeled {
  from: number
  /** The same as from for a moment, which has no width. */
  to: number
  /** How wide its name is. */
  width: number
}

export interface Placed {
  /** How many names are below it. */
  level: number
  /** Where the name begins and ends. */
  left: number
  right: number
  /** Where the line from the name down to the scale is. */
  line: number
}

/** About how wide a letter of the small text is. */
const letter = 6.3
const gap = 8

/** About how wide a small text is. */
export const widthOfText = (text: string) => text.length * letter

/**
 * Puts names above a scale so that none lies over another one, nor over the line that leads from a
 * higher one down to the scale. The last one is placed first. One without a place is undefined.
 */
export function placeLabels(items: Labeled[], space: number, levels = 3): (Placed | undefined)[] {
  const placed: Placed[] = []
  const fits = ({ level, left, right, line }: Placed) =>
    left >= 0 &&
    right <= space &&
    placed.every((other) => {
      if (other.level === level) return right + gap <= other.left || other.right + gap <= left
      const [upper, lower] = other.level > level ? [other.line, { left, right }] : [line, other]
      return upper < lower.left - 3 || upper > lower.right + 3
    })
  return items
    .toReversed()
    .map(({ from, to, width }) => {
      for (let level = 0; level < levels; level++) {
        const places = [{ level, left: from, right: from + width, line: from }]
        // Right above a part of the scale, a name that ends with it would stand above the part before.
        if (level > 0 || from === to) places.push({ level, left: to - width, right: to, line: to })
        const place = places.find(fits)
        if (place) {
          placed.push(place)
          return place
        }
      }
    })
    .toReversed()
}
