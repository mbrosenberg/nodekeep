import { HistoryKind } from '../gen/nodekeep/v1/history_pb'

/** What the history shows, as the address has it. */
export const historyParts = [
  { title: 'All', show: undefined, kind: HistoryKind.UNSPECIFIED },
  { title: 'Changes', show: 'changes', kind: HistoryKind.CHANGE },
  { title: 'Jobs', show: 'jobs', kind: HistoryKind.JOB },
  { title: 'Sign-ins', show: 'sign-ins', kind: HistoryKind.SIGN_IN },
  { title: 'Secret reads', show: 'secrets', kind: HistoryKind.SECRET_READ },
  { title: 'Terminal', show: 'terminal', kind: HistoryKind.TERMINAL },
] as const

/** How far back it goes. Without one in the address, that is a week. */
export const historySpans = [
  { title: 'The last 7 days', span: undefined, days: 7 },
  { title: 'The last 30 days', span: 'month', days: 30 },
  { title: 'Since the beginning', span: 'all', days: undefined },
] as const

export interface HistoryFilter {
  text?: string
  show?: (typeof historyParts)[number]['show']
  /** As an entry names them. */
  who?: string
  span?: (typeof historySpans)[number]['span']
  /** Only the requests that OpenBao has refused. */
  problems?: true
}

const textOf = (value: unknown) => (typeof value === 'number' ? String(value) : typeof value === 'string' && value ? value : undefined)

export const readHistoryFilter = (search: Record<string, unknown>): HistoryFilter => ({
  text: textOf(search.text),
  show: historyParts.find(({ show }) => show === search.show)?.show,
  who: textOf(search.who),
  span: historySpans.find(({ span }) => span === search.span)?.span,
  problems: search.problems === true ? true : undefined,
})
