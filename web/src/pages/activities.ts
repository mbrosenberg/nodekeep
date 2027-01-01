import { RunStatus, StepStatus } from '../gen/nodekeep/v1/change_pb'
import type { HistoryEntry } from '../gen/nodekeep/v1/history_pb'

/** A run in progress. */
export interface Activity {
  id: string
  title: string
  /** How many steps it has, and which one it is at, from 1. */
  steps: number
  step: number
}

/** The runs in progress, the newest first. One that another run has started is a part of that one. */
export function activitiesIn(entries: HistoryEntry[]): Activity[] {
  const found = new Map<string, Activity>()
  for (const { run } of entries) {
    if (run?.status !== RunStatus.RUNNING || run.parentRunId) continue
    const done = run.steps.filter(({ status }) => status !== StepStatus.PENDING && status !== StepStatus.RUNNING).length
    found.set(run.id, { id: run.id, title: run.title, steps: run.steps.length, step: Math.min(done + 1, run.steps.length) })
  }
  return [...found.values()]
}
