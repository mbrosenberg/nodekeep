import type { NodeTime } from './node-time'

const quarter = 900_000

/**
 * The full hours between two times that can be divided by every, as the clock of the node shows them.
 * Some zones are half an hour or a quarter away from the others.
 */
export function ticksIn(from: number, to: number, every: number, { clock }: Pick<NodeTime, 'clock'>) {
  const ticks: { at: number; text: string }[] = []
  for (let at = Math.ceil(from / quarter) * quarter; at <= to; at += quarter) {
    const text = clock(at)
    if (text.endsWith(':00') && Number(text.slice(0, 2)) % every === 0) ticks.push({ at, text })
  }
  return ticks
}
