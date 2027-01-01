import type { JobStart } from '../gen/nodekeep/v1/automation_pb'
import { type Run, RunStatus, StepStatus } from '../gen/nodekeep/v1/change_pb'
import { HistoryOutcome } from '../gen/nodekeep/v1/history_pb'
import { nearDay, tookOf } from '../ui/format'
import type { MarkKind } from '../ui/mark'

/** Returns for example "Failed at step 3 of 5". */
export function failureOf({ steps }: Run) {
  const own = steps.filter(({ goesBack }) => !goesBack)
  const at = own.findIndex(({ status }) => status === StepStatus.FAILED) + 1
  return `Failed${at > 0 && own.length > 1 ? ` at step ${at} of ${own.length}` : ''}`
}

/** The step that has taken back what the run had done. */
const wayBackOf = ({ steps }: Run) => steps.find(({ goesBack, status }) => goesBack && status === StepStatus.DONE)

/** How a run has ended, in a sentence or two. */
export function endOf(run: Run): { mark: MarkKind; text: string; more: string } {
  const took = tookOf(run.startTime, run.endTime)
  const back = wayBackOf(run)
  const kept = run.keptUntil ? ` Kept until ${nearDay(run.keptUntil)}.` : ''
  if (run.status === RunStatus.SUCCEEDED) return { mark: 'done', text: `Done${took && ` in ${took}`}.${kept}`, more: run.summary === 'Done.' ? '' : run.summary }
  if (run.status === RunStatus.CANCELED) return { mark: 'off', text: back ? 'Canceled, and went back.' : 'Canceled.', more: back?.result || (run.summary === 'The run was canceled.' ? '' : run.summary) }
  return { mark: 'wrong', text: `${failureOf(run)}${back ? ', and went back' : ''}.`, more: back?.result ?? '' }
}

export interface Outcome {
  mark: MarkKind
  /** What has come out of it, or at which step it has failed. Without a full stop. */
  title: string
  /** Why it has failed, in a sentence. */
  reason?: string
  /** What is as it was before. */
  back?: string
}

/** The same for a job that has looked for something, and has left no run. */
export const outcomeOfLook = ({ outcome, text }: Pick<JobStart, 'outcome' | 'text'>): Outcome =>
  outcome === HistoryOutcome.FAILED ? { mark: 'wrong', title: 'Could not look', reason: text } : { mark: 'done', title: text || 'Nothing new' }

const open = (text: string) => text.replace(/\.$/, '')

/** The same for a list, where what has come out of a run matters more than that it is over. */
export function outcomeOf(run: Run): Outcome {
  const back = wayBackOf(run)?.result || undefined
  if (run.status === RunStatus.RUNNING) return { mark: 'running', title: 'Runs now' }
  if (run.status === RunStatus.SUCCEEDED) return { mark: 'done', title: open(run.summary) || 'Done' }
  if (run.status === RunStatus.CANCELED) return { mark: 'off', title: 'Canceled', back }
  return { mark: 'wrong', title: failureOf(run), reason: run.summary, back }
}
