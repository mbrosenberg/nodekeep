import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { Job, JobStart, Playbook, PlaybookTask, PlaybookVariable } from '../gen/nodekeep/v1/automation_pb'
import { TaskEffect, VariableKind } from '../gen/nodekeep/v1/automation_pb'
import { HistoryOutcome } from '../gen/nodekeep/v1/history_pb'
import { count, duration, listOf } from '../ui/format'
import type { NodeTime } from '../ui/node-time'
import type { TimeMark } from '../ui/time-lane'

/** What a playbook is called: the name of its play, which says more than that of the playbook. */
export const nameOfPlaybook = ({ name, description }: Pick<Playbook, 'name' | 'description'>) => description || name

/** Where a playbook is from. */
export function originOf({ template, source, path }: Pick<Playbook, 'template' | 'source' | 'path'>) {
  if (template) return { text: `From the template “${template}”` }
  return source ? { text: `${source.repository}, ${path}`, literal: true } : { text: 'Written here' }
}

const effects: Record<TaskEffect, string> = {
  [TaskEffect.UNSPECIFIED]: '',
  [TaskEffect.GOES_BACK]: 'Goes back if a later step fails',
  [TaskEffect.STAYS]: 'Cannot be taken back',
}

/** What somebody should know about a task, besides what it does. */
export const noteOfTask = ({ effect, waitSeconds }: Pick<PlaybookTask, 'effect' | 'waitSeconds'>) => effects[effect] || (waitSeconds > 0 ? `Up to ${duration(waitSeconds * 1000).replace(/ 0 s$/, '')}` : '')

/** What there is to say about when a job starts, besides its schedule: the next time, or that it is off. */
export function nextOf({ settings, nextTime }: Pick<Job, 'settings' | 'nextTime'>, time: NodeTime) {
  if (!settings?.on) return 'off'
  return nextTime ? `next ${time.next(nextTime)}` : ''
}

/** When a job has looked and found nothing new, if that was after its last run. Such a look leaves no run. */
export function lookedOf({ recent, lastRun }: Pick<Job, 'recent' | 'lastRun'>) {
  const last = recent.at(-1)
  if (!last?.time || last.runId) return undefined
  return lastRun?.startTime && timestampMs(lastRun.startTime) > timestampMs(last.time) ? undefined : last.time
}

/** What is in the line of a job from a day ago until tomorrow. */
export const marksOf = ({ recent, starts }: Pick<Job, 'recent' | 'starts'>, now: number): TimeMark[] => [
  ...recent.flatMap(({ time, outcome }): TimeMark[] => (time && outcome !== HistoryOutcome.RUNNING ? [{ at: timestampMs(time), kind: outcome === HistoryOutcome.FAILED ? 'failed' : 'ran' }] : [])),
  ...starts.map(timestampMs).flatMap((at): TimeMark[] => (at > now ? [{ at, kind: 'planned' }] : [])),
]

/** Says the same to somebody who cannot see the line. */
export function textOfMarks(marks: TimeMark[], time: NodeTime) {
  const part = (kind: TimeMark['kind'], word: string) => {
    const some = marks.filter((mark) => mark.kind === kind)
    if (some.length === 0) return []
    return [`${word} ${some.length > 4 ? count(some.length, 'time') : listOf(some.map(({ at }) => `${time.day(at)} ${time.clock(at)}`))}.`]
  }
  return [...part('ran', 'Ran'), ...part('failed', 'Failed'), ...part('planned', 'Starts')].join(' ') || 'Nothing in these 48 hours.'
}

/** Says how many runs there were in the last day, and how many of them have failed. */
export function runsText(jobs: readonly { recent: readonly Pick<JobStart, 'outcome'>[] }[]) {
  const starts = jobs.flatMap(({ recent }) => recent)
  const failed = starts.filter(({ outcome }) => outcome === HistoryOutcome.FAILED).length
  return `${count(starts.length, 'run')} in the last 24 hours${failed > 0 ? `, ${failed} failed` : ''}.`
}

/** A name for a job that nobody has to think of: what its playbook does, with the app that it is for. */
export function nameForJob(title: string, variables: PlaybookVariable[], values: Record<string, string>, apps: { name: string; title: string }[]) {
  const app = variables.filter(({ kind }) => kind === VariableKind.APP).map(({ name, value }) => apps.find((app) => app.name === (values[name] || value))?.title)[0]
  return app ? title.replace(/\ban app\b/, app) : title
}
