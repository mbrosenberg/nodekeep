import { useRef, useState } from 'react'
import { errorMessage, startScan, startScanOf, type ScanRequest } from '../api/client'
import { useLive } from './live'

/**
 * What a scan that was started here is doing: waiting for the host to accept
 * it, running, or over. Idle means that nothing was started for the key.
 */
export type ScanPhase = 'idle' | 'queued' | 'scanning' | 'done' | 'failed'

interface Started {
  key: string
  runId?: string
  failure?: string
}

/**
 * Starts scans of single containers, images, or stacks, or of everything, and
 * tells what became of them. The host scans one selection at a time, so everything is busy while
 * any scan runs, whoever has started it.
 */
export function useScans() {
  const { runs, receiveRun } = useLive()
  const [started, setStarted] = useState<Started>()
  const latest = useRef(0)
  const running = Object.values(runs).find((run) => run.kind === 'security.scan' && run.status === 'running')

  /** Without a filter, the scan covers every image and the packages of the host. */
  const start = async (key: string, filter?: ScanRequest) => {
    const attempt = ++latest.current
    setStarted({ key })
    try {
      const run = await (filter ? startScanOf(filter) : startScan())
      receiveRun(run)
      if (latest.current === attempt) setStarted({ key, runId: run.id })
    } catch (cause) {
      if (latest.current === attempt) setStarted({ key, failure: errorMessage(cause) })
    }
  }

  const own = (key: string) => (started?.key === key ? started : undefined)
  const phase = (key: string): ScanPhase => {
    const mine = own(key)
    if (!mine) return 'idle'
    if (mine.failure) return 'failed'
    if (mine.runId === undefined) return 'queued'
    const status = runs[mine.runId]?.status ?? 'running'
    if (status === 'running') return 'scanning'
    return status === 'succeeded' ? 'done' : 'failed'
  }
  const queued = started !== undefined && started.runId === undefined && started.failure === undefined
  return {
    start,
    phase,
    runId: (key: string) => own(key)?.runId,
    failure: (key: string) => own(key)?.failure,
    /** Whether a scan is waiting or running, so that another one cannot start. */
    busy: queued || running !== undefined,
    /** A scan in progress that was not started for a key on this page. */
    foreign: running && running.id !== started?.runId ? running : undefined,
  }
}

export type Scans = ReturnType<typeof useScans>

/** The label of a button that starts a scan, which tells what the scan is doing. */
export function scanLabel(scans: Scans, id: string, idle: string): string {
  const phase = scans.phase(id)
  if (phase === 'queued') return 'Queued…'
  return phase === 'scanning' ? 'Scanning…' : idle
}
