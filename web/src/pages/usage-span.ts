/** How far back the charts of the load can go. */
export const spans = [
  { days: undefined, title: '24 hours' },
  { days: 7, title: '7 days' },
  { days: 30, title: '30 days' },
] as const

export interface Span {
  days?: (typeof spans)[number]['days']
}

export const readSpan = (search: Record<string, unknown>): Span => ({ days: spans.find(({ days }) => days === search.days)?.days })
