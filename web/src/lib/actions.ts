import { useState } from 'react'
import { errorMessage, syncGit, type Run } from '../api/client'
import { useLive } from './live'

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

export type Sync = ReturnType<typeof useSync>

/**
 * Starts one run at a time. The last one stays known until the server has
 * accepted the next.
 */
export function useStartRun() {
  const { receiveRun, runs } = useLive()
  const [state, setState] = useState<{ starting: boolean; runId?: string; failure?: string }>({ starting: false })
  const start = async (request: () => Promise<Run>) => {
    setState(({ runId }) => ({ starting: true, runId }))
    try {
      const run = await request()
      receiveRun(run)
      setState({ starting: false, runId: run.id })
    } catch (cause) {
      setState(({ runId }) => ({ starting: false, runId, failure: errorMessage(cause) }))
    }
  }
  const busy = state.starting || (state.runId !== undefined && runs[state.runId]?.status === 'running')
  return { runId: state.runId, failure: state.failure, busy, start, reset: () => setState({ starting: false }) }
}

export type StartRun = ReturnType<typeof useStartRun>
