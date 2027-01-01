import { timestampMs } from '@bufbuild/protobuf/wkt'
import { factsOf } from './changes'
import { type Run, RunStatus, StepStatus, SubjectKind } from './gen/nodekeep/v1/change_pb'
import { createStore, useStore } from './store'

/** Something that a run is about, such as the app with a name. The node has no name. */
export interface About {
  kind: SubjectKind
  name: string
  /** What a container belongs to. Most of what changes an app changes its containers too. */
  workload?: string
}

/** A change that has to wait, because another run changes the same thing. */
export interface Waiting {
  key: number
  title: string
  /** The title of the run that it waits for. */
  blocker: string
  stop: () => void
}

interface Activity {
  running: readonly Run[]
  /** What has ended lately, the newest first. */
  ended: readonly Run[]
  /** The runs that have failed since somebody has looked at them. */
  failed: readonly string[]
  waiting: readonly Waiting[]
  /** The last one that has ended while this page was open. */
  last?: Run
  /** Whether nobody tells anything now, because the connection is lost. */
  lost?: boolean
}

const isRunning = (run: Run) => run.status === RunStatus.RUNNING

/** Who starts the jobs when it is their time. */
export const scheduler = 'Schedule'

/** A job that has done its work by itself is nothing that somebody has to see here. The history has it. */
const isWorthAWord = (run: Run) => !run.parentRunId && !(run.actor === scheduler && run.status === RunStatus.SUCCEEDED)

const byEnd = (a: Run, b: Run) => (b.endTime ? timestampMs(b.endTime) : 0) - (a.endTime ? timestampMs(a.endTime) : 0)

/**
 * Returns what goes on and what has ended after news about some runs. The first news of a connection
 * has all of them. One that another run has started is a part of that one.
 */
export function afterNews(before: Activity, news: readonly Run[], isFirst = false): Activity {
  if (news.length === 0 && !isFirst) return before
  const running = new Map(isFirst ? [] : before.running.map((run) => [run.id, run]))
  const ended = new Map(isFirst ? [] : before.ended.map((run) => [run.id, run]))
  const known = new Set(before.ended.map(({ id }) => id))
  const went = new Set(before.running.map(({ id }) => id))
  const failed = [...before.failed]
  let { last } = before
  for (const run of news) {
    if (isRunning(run)) {
      // Two streams tell about the same run, and one of them can be late.
      if (!run.parentRunId && !known.has(run.id)) running.set(run.id, run)
      continue
    }
    running.delete(run.id)
    if (isWorthAWord(run)) ended.set(run.id, run)
    if (run.parentRunId || known.has(run.id) || (isFirst && !went.has(run.id))) continue
    last = run
    if (run.status === RunStatus.FAILED) failed.push(run.id)
  }
  return { ...before, last, lost: false, running: [...running.values()], ended: [...ended.values()].sort(byEnd), failed }
}

export const nothing: Activity = { running: [], ended: [], failed: [], waiting: [] }

const activity = createStore(nothing)
const change = (changed: Partial<Activity>) => activity.set({ ...activity.get(), ...changed })

/** Takes what the node tells about its runs. */
export const hearOf = (news: readonly Run[], isFirst: boolean) => activity.set(afterNews(activity.get(), news, isFirst))

/** Takes the end of a run from whoever has followed it, which can be earlier than the events. */
export const hearOfEnd = (run: Run) => hearOf([run], false)

/** Says that the connection is lost. */
export const loseSight = () => change({ lost: true })

/** Says that somebody has seen that a run has failed, or has seen all of them. */
export const sawFailure = (id?: string) => {
  const before = activity.get().failed
  const failed = id ? before.filter((other) => other !== id) : []
  if (failed.length < before.length) change({ failed })
}

export const canRestart = ({ change }: Run) => factsOf(change).restarts === true

/** Whether Nodekeep is away because of what a run does. */
export const isRestarting = ({ lost, running }: Activity) => lost === true && running.some(canRestart)

export const endWaiting = (key: number) => change({ waiting: activity.get().waiting.filter((waiting) => waiting.key !== key) })
export const addWaiting = (waiting: Waiting) => change({ waiting: [...activity.get().waiting.filter(({ key }) => key !== waiting.key), waiting] })

/** What goes on right now and what has ended lately, whoever has started it. */
export const useActivity = () => useStore(activity)

/** The run in progress that is right, if there is one. Nothing renders again because of another run. */
export const useRunning = (isRight: (run: Run) => boolean) => useStore(activity, ({ running }) => running.find(isRight))

/** Whether a run has failed since somebody has looked at the failures. */
export const useIsNewFailure = (id: string) => useStore(activity, ({ failed }) => failed.includes(id))

/** Whether a run is about something. */
export const isAbout = ({ subjects }: Run, about?: About) => about !== undefined && subjects.some(({ kind, name }) => kind === about.kind && name === about.name)

/** Whether a run changes something, either by itself or together with the app that it belongs to. */
export const affects = (run: Run, about?: About) =>
  isAbout(run, about) ||
  (about?.workload !== undefined &&
    !factsOf(run.change).aside &&
    // A run that names containers changes only those.
    !run.subjects.some(({ kind }) => kind === SubjectKind.CONTAINER) &&
    isAbout(run, { kind: SubjectKind.WORKLOAD, name: about.workload }))

/** The run in progress that changes something. */
export const useRunAbout = (about?: About) => useRunning((run) => affects(run, about))

/** The open terminal in a container. Everybody has their own, so that of the user comes first. */
export function terminalIn(running: readonly Run[], container: string, isOwn: (run: Run) => boolean) {
  const open = running.filter((run) => run.terminal && isAbout(run, { kind: SubjectKind.CONTAINER, name: container }))
  return open.find(isOwn) ?? open[0]
}

/** Returns at which of its steps a run is, from 1. */
export function stepOf({ steps }: Run) {
  const done = steps.filter(({ status }) => status !== StepStatus.PENDING && status !== StepStatus.RUNNING).length
  return Math.min(done + 1, steps.length)
}

/** Says at which step a run is, if it has several. */
export const stepText = (run: Run) => (run.steps.length > 1 ? `Step ${stepOf(run)} of ${run.steps.length}` : '')

/** Says what a run does, such as "Updating to 2.4.1". */
export function doingOf({ change, differences }: Run) {
  const word = factsOf(change).doing ?? (change.startsWith('remove_') ? 'Removing' : 'Changing')
  const [only, ...others] = differences
  return word === 'Updating' && only?.after && others.length === 0 ? `${word} to ${only.after}` : word
}

/** Whether nothing is left of what a run has done. */
export const wentBack = ({ status, steps }: Run) =>
  status !== RunStatus.RUNNING && (steps.some((step) => step.goesBack && step.status === StepStatus.DONE) || (status === RunStatus.CANCELED && !steps.some((step) => step.status === StepStatus.DONE)))
