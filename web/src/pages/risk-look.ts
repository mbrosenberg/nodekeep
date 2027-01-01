import type { MarkKind } from '../ui/mark'

type Band = 'critical' | 'high' | 'medium' | 'low'

/** How bad a risk from 0 to 100 is. */
export const bandOf = (risk: number): Band => (risk >= 75 ? 'critical' : risk >= 50 ? 'high' : risk >= 25 ? 'medium' : 'low')

interface Look {
  title: string
  /** The color of the number. */
  text: string
  /** The color of a bar. */
  bg: string
}

export const riskLooks: Record<Band, Look> = {
  critical: { title: 'Critical', text: 'text-red', bg: 'bg-red' },
  high: { title: 'High', text: 'text-orange', bg: 'bg-orange' },
  medium: { title: 'Medium', text: 'text-yellow', bg: 'bg-yellow' },
  low: { title: 'Low', text: 'text-bone-2', bg: 'bg-ash' },
}

/** How a risk looks. Nothing at all is not a low one. */
export const lookOfRisk = (risk: number): Look => (risk === 0 ? { title: 'None', text: 'text-bone-3', bg: 'bg-ash' } : riskLooks[bandOf(risk)])

/** The sign of a risk where most things have none. A low one is nothing special. */
export function markOfRisk(risk: number): MarkKind | undefined {
  const band = bandOf(risk)
  return band === 'low' ? undefined : band === 'critical' ? 'wrong' : 'look'
}
