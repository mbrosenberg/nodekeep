import type { MarkKind } from '../ui/mark'

type Band = 'critical' | 'high' | 'medium' | 'low'

/** How bad a risk from 0 to 100 is. */
const bandOf = (risk: number): Band => (risk >= 75 ? 'critical' : risk >= 50 ? 'high' : risk >= 25 ? 'medium' : 'low')

interface Look {
  title: string
  /** Where on the scale the band begins. */
  from: number
  /** The color of the number. */
  text: string
  /** The color of a bar. */
  bg: string
}

export const riskLooks: Record<Band, Look> = {
  critical: { title: 'Critical', from: 75, text: 'text-red', bg: 'bg-red' },
  high: { title: 'High', from: 50, text: 'text-orange', bg: 'bg-orange' },
  medium: { title: 'Medium', from: 25, text: 'text-yellow', bg: 'bg-yellow' },
  low: { title: 'Low', from: 0, text: 'text-bone-2', bg: 'bg-ash' },
}

export const lookOfRisk = (risk: number) => riskLooks[bandOf(risk)]

/** The sign of a risk where most things have none. A low one is nothing special. */
export function markOfRisk(risk: number): MarkKind | undefined {
  const band = bandOf(risk)
  return band === 'low' ? undefined : band === 'critical' ? 'wrong' : 'look'
}
