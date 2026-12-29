import { useRef, useState } from 'react'
import { errorMessage, syncGit, type Run } from '../api/client'
import { useLive } from './live'
import type { RunKind } from './runs'
import { StepUpCanceledError, useStepUp } from './stepUp'
import { useResource } from './useResource'

/** Starts a sync. The run is known once it has ended, or takes long. */
export function useSync() {
  const { git, receiveGit } = useLive()
  const [state, setState] = useState<{ requested: boolean; runId?: string; failure?: string }>({ requested: false })
  const sync = async () => {
    setState({ requested: true })
    try {
      const { run_id: runId, git } = await syncGit()
      receiveGit(git)
      setState({ requested: false, runId })
    } catch (cause) {
      setState({ requested: false, failure: errorMessage(cause) })
    }
  }
  return { ...state, sync, syncing: state.requested || git?.sync_state === 'syncing' }
}

/**
 * Starts one run at a time. The last one stays known until the server has
 * accepted the next. While it is starting, the run is queued: the server has
 * not accepted it yet, or waits for the user to confirm their identity. After a reset, a late answer is not shown any more. It is
 * not a failure if the user cancels a step-up.
 */
export function useStartRun() {
  const { receiveRun, runs } = useLive()
  const [state, setState] = useState<{ starting: boolean; runId?: string; failure?: string }>({ starting: false })
  const latest = useRef(0)
  const start = async (request: () => Promise<Run>) => {
    const attempt = ++latest.current
    setState(({ runId }) => ({ starting: true, runId }))
    try {
      const run = await request()
      receiveRun(run)
      if (latest.current === attempt) setState({ starting: false, runId: run.id })
    } catch (cause) {
      const failure = cause instanceof StepUpCanceledError ? undefined : errorMessage(cause)
      if (latest.current === attempt) setState(({ runId }) => ({ starting: false, runId, failure }))
    }
  }
  const busy = state.starting || (state.runId !== undefined && runs[state.runId]?.status === 'running')
  const reset = () => {
    latest.current++
    setState({ starting: false })
  }
  return { runId: state.runId, failure: state.failure, starting: state.starting, busy, start, reset }
}

export type StartRun = ReturnType<typeof useStartRun>

/**
 * Like useStartRun, for work that exists only once on the host. While somebody
 * else has started it, their run is shown.
 */
export function useStartJob(kind: RunKind) {
  const { runs } = useLive()
  const own = useStartRun()
  const running = Object.values(runs).find((run) => run.kind === kind && run.status === 'running')
  return { runId: running?.id ?? own.runId, failure: own.failure, starting: own.starting && running === undefined, busy: own.busy || running !== undefined, start: own.start }
}

export type StartJob = ReturnType<typeof useStartJob>

/**
 * Like useStartJob, for work that requires a step-up. While request is set, the
 * user has to confirm their identity. validUntil tells how long that lasts.
 */
export function useProtectedJob(kind: RunKind) {
  const job = useStartJob(kind)
  const { request, run } = useStepUp()
  // A step-up can happen between any two of these.
  const { data: me } = useResource('/api/v1/me', undefined, `${job.runId} ${job.busy}`)
  const start = (action: () => Promise<Run>) => job.start(() => run(action))
  return { ...job, start, request, validUntil: me?.step_up_valid_until }
}

/** Like useStartRun, for a change that requires a step-up. While request is set, the user has to confirm their identity. */
export function useProtectedRun() {
  const own = useStartRun()
  const { request, run } = useStepUp()
  const start = (action: () => Promise<Run>) => own.start(() => run(action))
  return { ...own, start, request }
}
