import { searchText } from './security-filter'

/** How far back a log can go, in hours. Without a choice, it shows all that is still there. */
export const logTimes: [number, string][] = [
  [1, 'Last hour'],
  [24, 'Last 24 hours'],
  [7 * 24, 'Last 7 days'],
  [30 * 24, 'Last 30 days'],
]

/** What the address of a page with a log says about the lines that it shows. */
export interface LogFilter {
  text?: string
  problems?: true
  hours?: number
}

export const readLogFilter = ({ text, problems, hours }: Record<string, unknown>): LogFilter => ({
  text: searchText(text),
  problems: problems === true || undefined,
  hours: logTimes.find(([known]) => known === hours)?.[0],
})
