import { useSyncExternalStore } from 'react'
import { type Run, RunStatus, StepStatus } from './gen/nodekeep/v1/change_pb'

/** Returns which runs are in progress after news about some. One that another run has started is a part of that one. */
export function inProgress(before: readonly Run[], news: readonly Run[]): readonly Run[] {
  if (news.length === 0) return before
  const runs = new Map(before.map((run) => [run.id, run]))
  for (const run of news) {
    if (run.status === RunStatus.RUNNING && !run.parentRunId) runs.set(run.id, run)
    else runs.delete(run.id)
  }
  return [...runs.values()]
}

/** Returns at which of its steps a run is, from 1. */
export function stepOf({ steps }: Run) {
  const done = steps.filter(({ status }) => status !== StepStatus.PENDING && status !== StepStatus.RUNNING).length
  return Math.min(done + 1, steps.length)
}

let running: readonly Run[] = []
const listeners = new Set<() => void>()

/** Takes what the node tells about its runs. The first news of a connection has all that are in progress. */
export function hearOf(news: readonly Run[], isFirst: boolean) {
  running = inProgress(isFirst ? [] : running, news)
  for (const listener of listeners) listener()
}

const listen = (listener: () => void) => {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

/** What goes on right now, whoever has started it. */
export const useRunning = () => useSyncExternalStore(listen, () => running)
