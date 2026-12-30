import type { Tone } from '../ui/tone'

type Band = 'critical' | 'high' | 'medium' | 'low'

/** How bad a risk from 0 to 100 is. */
const bandOf = (risk: number): Band => (risk >= 75 ? 'critical' : risk >= 50 ? 'high' : risk >= 25 ? 'medium' : 'low')

export const riskLooks: Record<Band, { title: string; text: string; bg: string; field: string; stroke: string }> = {
  critical: { title: 'Risk 75 to 100', text: 'text-critical', bg: 'bg-critical', field: 'bg-critical-bg', stroke: 'stroke-critical' },
  high: { title: '50 to 74', text: 'text-high', bg: 'bg-high', field: 'bg-high-bg', stroke: 'stroke-high' },
  medium: { title: '25 to 49', text: 'text-medium', bg: 'bg-medium', field: 'bg-medium-bg', stroke: 'stroke-medium' },
  low: { title: '0 to 24', text: 'text-low', bg: 'bg-low', field: 'bg-low-bg', stroke: 'stroke-low' },
}

export const lookOfRisk = (risk: number) => riskLooks[bandOf(risk)]

/** The color of a risk where most things have none. A low one is nothing special. */
export function toneOfRisk(risk: number): Tone | undefined {
  const band = bandOf(risk)
  return band === 'low' ? undefined : band
}
