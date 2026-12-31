import type { CrashReport } from '../gen/nodekeep/v1/change_pb'

/** Why a run has failed: the first reason as a title, and all that it does not say. */
export function reasonOf(summary: string, crashes: Pick<CrashReport, 'reason' | 'hint'>[]) {
  const [first] = crashes
  if (!first) return { title: 'This did not work', text: summary }
  // The summary begins with the reasons, and goes on with what could not be taken back.
  const rest = summary.replace(`${first.reason}.`, '').trim()
  return { title: first.reason, text: [first.hint, rest].filter(Boolean).join(' ') }
}
