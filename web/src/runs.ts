import { timestampMs } from '@bufbuild/protobuf/wkt'
import { useSyncExternalStore } from 'react'
import { type Run, RunStatus, StepStatus, SubjectKind } from './gen/nodekeep/v1/change_pb'

/** Something that a run is about, such as the app with a name. The node has no name. */
export interface About {
  kind: SubjectKind
  name: string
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
const scheduler = 'Schedule'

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

let activity = nothing
const listeners = new Set<() => void>()

function setActivity(next: Activity) {
  if (next === activity) return
  activity = next
  for (const listener of listeners) listener()
}

/** Takes what the node tells about its runs. */
export const hearOf = (news: readonly Run[], isFirst: boolean) => setActivity(afterNews(activity, news, isFirst))

/** Takes the end of a run from whoever has followed it, which can be earlier than the events. */
export const hearOfEnd = (run: Run) => setActivity(afterNews(activity, [run]))

/** Says that the connection is lost. */
export const loseSight = () => setActivity({ ...activity, lost: true })

/** Says that somebody has seen that a run has failed, or has seen all of them. */
export const sawFailure = (id?: string) => {
  const failed = id ? activity.failed.filter((other) => other !== id) : []
  if (failed.length < activity.failed.length) setActivity({ ...activity, failed })
}

/** The runs during which nobody can reach Nodekeep for a while. */
const restarts = ['update_nodekeep', 'follow_version', 'restore_release', 'restart_node', 'shut_down_node']

/** Whether Nodekeep is away because of what a run does. */
export const isRestarting = ({ lost, running }: Activity) => lost === true && running.some(({ change }) => restarts.includes(change))
export const canRestart = ({ change }: Run) => restarts.includes(change)

export const addWaiting = (waiting: Waiting) => setActivity({ ...activity, waiting: [...activity.waiting.filter(({ key }) => key !== waiting.key), waiting] })
export const endWaiting = (key: number) => setActivity({ ...activity, waiting: activity.waiting.filter((waiting) => waiting.key !== key) })

const listen = (listener: () => void) => {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

/** What goes on right now and what has ended lately, whoever has started it. */
export const useActivity = () => useSyncExternalStore(listen, () => activity)

/** Whether a run is about something. */
export const isAbout = ({ subjects }: Run, about?: About) => about !== undefined && subjects.some(({ kind, name }) => kind === about.kind && name === about.name)

/** The run in progress that is about something. */
export const useRunAbout = (about?: About) => useActivity().running.find((run) => isAbout(run, about))

/** Returns at which of its steps a run is, from 1. */
export function stepOf({ steps }: Run) {
  const done = steps.filter(({ status }) => status !== StepStatus.PENDING && status !== StepStatus.RUNNING).length
  return Math.min(done + 1, steps.length)
}

/** What a run does, before its end, by the name of its change in the contract. */
const doings: Partial<Record<string, string>> = {
  restart: 'Restarting',
  stop: 'Stopping',
  start: 'Starting',
  control_service: 'Changing',
  add_app: 'Adding',
  set_app_version: 'Updating',
  update_workloads: 'Updating',
  apply_patches: 'Updating',
  update_nodekeep: 'Updating',
  upgrade_database: 'Updating',
  back_up: 'Backing up',
  restore_app: 'Restoring',
  restore_files: 'Restoring',
  restore_kept: 'Bringing back',
  undo_run: 'Going back',
  restore_app_version: 'Going back',
  repair_workload: 'Repairing',
  move_data: 'Moving data',
  scan: 'Scanning',
  check_hardening: 'Checking',
  check_playbook: 'Checking',
  test_backup: 'Testing',
  test_database_upgrade: 'Testing',
  test_app_email: 'Testing',
  run_job: 'Running',
  run_playbook: 'Running',
}

/** Says what a run does, such as "Updating to 2.4.1". */
export function doingOf({ change, differences }: Run) {
  const word = doings[change] ?? (change.startsWith('remove_') ? 'Removing' : 'Changing')
  const [only, ...others] = differences
  return word === 'Updating' && only?.after && others.length === 0 ? `${word} to ${only.after}` : word
}
