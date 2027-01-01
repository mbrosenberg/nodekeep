/** Returns a round number that is not less than value, and whose half is a whole number too. */
export function evenTop(value: number): number {
  for (let power = 1; ; power *= 10) {
    const top = [2, 4, 6, 8, 10, 12, 16].map((step) => step * power).find((top) => top >= value)
    if (top !== undefined) return top
  }
}
