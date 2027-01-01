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
  /** Only the lines of this container, if the page has several. */
  container?: string
}

/** The log of the node can show one of its services. */
export interface NodeLogFilter extends LogFilter {
  service?: string
}

export const readLogFilter = ({ text, problems, hours, container }: Record<string, unknown>): LogFilter => ({
  text: searchText(text),
  problems: problems === true || undefined,
  container: searchText(container),
  hours: logTimes.find(([known]) => known === hours)?.[0],
})

export const readNodeLogFilter = (search: Record<string, unknown>): NodeLogFilter => ({ ...readLogFilter(search), service: searchText(search.service) })
