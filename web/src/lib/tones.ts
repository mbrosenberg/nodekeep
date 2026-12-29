/** Meaning of a color. Muted means that nothing is known, not that all is well. */
export type Tone = 'ok' | 'info' | 'warn' | 'fail' | 'muted'

export const dotColors: Record<Tone, string> = {
  ok: 'bg-mint',
  info: 'bg-sky',
  warn: 'bg-amber',
  fail: 'bg-rose',
  muted: 'bg-faint',
}

const appColors: Record<string, string> = {
  budget: 'bg-emerald/15 text-mint',
  photos: 'bg-sky/15 text-sky',
  recipes: 'bg-amber/13 text-amber',
  notes: 'bg-violet/16 text-violet',
  docs: 'bg-rose/14 text-rose',
}

/** Background and foreground of an icon badge. */
export function iconColors(icon: string | undefined): string {
  return (icon !== undefined && Object.hasOwn(appColors, icon) && appColors[icon]) || 'bg-muted/13 text-slate-300'
}

/** Tone of a resource that is used up to the given percentage. */
export function usageTone(percent: number): Tone {
  if (percent >= 95) return 'fail'
  return percent >= 85 ? 'warn' : 'ok'
}
