import { useEffect } from 'react'
import { get, type Run, type RunLogLine } from '../api/client'
import { useLive } from './live'
import { useLoaded, useResource, type ResourceState } from './useResource'

/**
 * How often a run in progress is requested. Events announce progress sooner, but
 * the stream can be interrupted.
 */
const PROGRESS_MS = 3_000

const untilFinished = (run: Run) => (run.finished_at === null ? PROGRESS_MS : undefined)

/** Follows a run until it ends. */
export function useRun(id: string): { run?: Run; error?: string } {
  const { runs, receiveRun } = useLive()
  const announced = runs[id]
  const { data, error } = useResource(`/api/v1/admin/runs/${id}`, untilFinished, announced?.status)

  // A run changes only when it ends. Runs from before the page was loaded are of
  // no interest to the other views.
  const recent = announced !== undefined
  useEffect(() => {
    if (data?.finished_at && recent) receiveRun(data)
  }, [data, recent, receiveRun])

  const run = announced ?? data
  return { run, error: run ? undefined : error }
}

async function loadLines(id: string, signal: AbortSignal, background: boolean, previous: RunLogLine[] = []): Promise<RunLogLine[]> {
  const { lines } = await get(`/api/v1/admin/runs/${id}/logs?after=${previous.at(-1)?.sequence ?? 0}`, signal, background)
  return lines.length === 0 ? previous : [...previous, ...lines]
}

/** The log of a run. It grows whenever an event reports new lines, and is complete once the run has ended. */
export function useRunLog({ id, status }: Run): ResourceState<RunLogLine[]> {
  const announced = useLive().runs[id]
  return useLoaded(id, loadLines, status === 'running' ? PROGRESS_MS : undefined, announced)
}
