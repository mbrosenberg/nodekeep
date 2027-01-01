import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { LinkProps } from '@tanstack/react-router'
import type { Job } from '../gen/nodekeep/v1/automation_pb'
import { type Run, RunStatus, StepStatus } from '../gen/nodekeep/v1/change_pb'
import { type HistoryEntry, HistoryKind } from '../gen/nodekeep/v1/history_pb'
import { scheduler } from '../runs'
import { clock, dayInText, isToday, nameOf } from '../ui/format'
import { jobOf, keyOfRow } from './history-rows'

/** An entry of the history as the overview tells it. */
export interface Happening {
  key: string
  /** In milliseconds. */
  time: number
  clock: string
  mark?: 'wrong' | 'running'
  title: string
  /** Who it was, and from where or when. */
  by: string
  /** All that there is to say about it. */
  text: string
  /** What the picture calls it. */
  label: string
  /** What is wrong matters most there, and a sign-in least. */
  rank: number
  link: LinkProps
  /** The run, if somebody can take it back. */
  undo?: Run
}

/** Says for example "failed at step 3 of 5". */
function failure({ steps }: Run) {
  const step = steps.findIndex(({ status }) => status === StepStatus.FAILED) + 1
  return step > 0 && steps.length > 1 ? `failed at step ${step} of ${steps.length}` : 'failed'
}

const withoutStop = (sentence: string) => sentence.replace(/\.$/, '')

/** The first sentence is what matters, such as what has come out of a job. */
const firstOf = (summary: string) => withoutStop(/^.*?\.(?=\s\p{Lu}|$)/su.exec(summary)?.[0] ?? summary)

function titleOf({ title, run, denied }: HistoryEntry, job: string) {
  if (denied) return `${title} was refused`
  if (run?.status === RunStatus.RUNNING) return `${title} is running`
  if (run?.status === RunStatus.FAILED) return `${job || title} ${failure(run)}`
  if (run?.status === RunStatus.CANCELED) return `${title} was canceled`
  return (job && run?.summary && firstOf(run.summary)) || title
}

/** Returns where an entry leads: to the run while it goes on, or else to its place in the history. */
function linkOf(entry: HistoryEntry, time: number): LinkProps {
  const { run, kind } = entry
  if (run?.status === RunStatus.RUNNING) return { to: '.', search: ((shown: object) => ({ ...shown, run: run.id })) as never }
  const days = (Date.now() - time) / 86_400_000
  const span = days < 7 ? undefined : days < 30 ? 'month' : 'all'
  return { to: '/history', search: { span, ...(run ? { open: keyOfRow(entry) } : kind === HistoryKind.SIGN_IN ? { show: 'sign-ins' } : {}) } }
}

const most = 24
const short = (text: string) => (text.length > most ? `${text.slice(0, most - 1).trimEnd()}…` : text)

export function happeningOf(entry: HistoryEntry, jobs: Pick<Job, 'name' | 'settings'>[]): Happening | undefined {
  const { time, title, detail, run, actor, denied, kind } = entry
  if (!time) return
  const job = run?.job ? jobOf(entry, jobs) : ''
  const isFailed = denied || run?.status === RunStatus.FAILED
  const person = nameOf(actor)
  const isSignIn = kind === HistoryKind.SIGN_IN && !denied
  const at = clock(time)
  const name = isSignIn ? `${person.split(' ')[0]} ${title.toLowerCase()}` : denied ? `${person.split(' ')[0]} was refused` : job || title
  const who = actor === scheduler ? `Job ${job || title}` : person
  const words = titleOf(entry, job)
  const more = [run?.undoneByRunId && 'undone', !isToday(time) && dayInText(time)]
  // Which browser it was is for the picture, where there is more space.
  const from = /from .*/.exec(firstOf(detail))?.[0] ?? firstOf(detail)
  return {
    key: keyOfRow(entry),
    time: timestampMs(time),
    clock: at,
    mark: isFailed ? 'wrong' : run?.status === RunStatus.RUNNING ? 'running' : undefined,
    title: words,
    by: [who, isSignIn && from, ...more].filter(Boolean).join(', '),
    text: `${words}. ${[who, isSignIn && firstOf(detail), ...more].filter(Boolean).join(', ')}.`,
    label: `${short(`${name}${run?.status === RunStatus.FAILED ? ' failed' : ''}`)} ${at}`,
    rank: isFailed || run?.status === RunStatus.RUNNING ? 0 : isSignIn ? 2 : 1,
    link: linkOf(entry, timestampMs(time)),
    undo: run?.canUndo ? run : undefined,
  }
}
