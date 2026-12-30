export type Tone = 'good' | 'running' | 'critical' | 'high' | 'medium' | 'muted'

export const toneTexts: Record<Tone, string> = {
  good: 'text-ink', running: 'text-running', critical: 'text-critical', high: 'text-high', medium: 'text-medium', muted: 'text-muted',
}
