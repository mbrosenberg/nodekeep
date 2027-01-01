import { inUnit, units } from './format'

/** A length that divides a scale into parts that are easy to count. */
const steps = [1, 2, 5, 10, 20, 50, 100, 200, 500]
/** How many numbers a scale has after its 0 at most. */
const numbers = 5

interface Tick {
  /** Where it is, from 0 to 1. */
  at: number
  /** What it says. Most of them say nothing. */
  text?: string
}

/** The ticks of a scale from 0 to so many bytes: five for each number. */
export function ticksOf(total: number): Tick[] {
  const [amount, unit] = inUnit(total)
  if (!(amount > 0)) return []
  const step = steps.find((step) => amount / step < numbers + 1) ?? 1000
  const length = Math.floor((amount / step) * 5 + 1e-9)
  return Array.from({ length: length + 1 }, (_, index) => ({
    at: (index * step) / 5 / amount,
    text: index === 0 ? '0' : index % 5 === 0 ? `${(index / 5) * step} ${units[unit]}` : undefined,
  }))
}
