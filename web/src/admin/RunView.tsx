import { useEffect, useMemo, useState } from 'react'
import type { Run } from '../api/client'
import { Drawer } from '../components/Drawer'
import { Icon, type IconName } from '../components/Icon'
import { LogView } from '../components/LogView'
import { ErrorLine, LiveDot, Pill, Progress } from '../components/ui'
import { dayAndTime, duration, stopwatch, timeOfDay } from '../lib/format'
import { shortSha } from '../lib/git'
import { runKindLabel, runStatuses, runTones } from '../lib/runs'
import { useRun, useRunLog } from '../lib/useRun'

const statusIcons: Record<Exclude<Run['status'], 'running'>, IconName> = { succeeded: 'check', failed: 'failed', canceled: 'close' }

/** The state of a run. A run in progress has a dot that moves. */
export function RunPill({ status }: { status: Run['status'] }) {
  if (status !== 'running') {
    return (
      <Pill tone={runTones[status]} icon={statusIcons[status]}>
        {runStatuses[status]}
      </Pill>
    )
  }
  return (
    <span className="inline-flex h-6 items-center gap-2 rounded-full border border-emerald/30 bg-emerald/10 pr-2.5 pl-2 text-[12px] leading-none font-medium whitespace-nowrap text-mint">
      <LiveDot />
      {runStatuses.running}
    </span>
  )
}

/** A run that the host has not accepted yet. */
export function QueuedPill() {
  return (
    <Pill tone="warn" icon="clock">
      Queued
    </Pill>
  )
}

/** The time since a run has started, as a clock that runs until the run ends. */
export function Elapsed({ run }: { run: Pick<Run, 'started_at' | 'finished_at'> }) {
  const [now, setNow] = useState(() => Date.now())
  const running = run.finished_at === null
  useEffect(() => {
    if (!running) return
    const timer = window.setInterval(() => setNow(Date.now()), 1_000)
    return () => window.clearInterval(timer)
  }, [running])
  const end = run.finished_at === null ? now : Date.parse(run.finished_at)
  return (
    <time role="timer" aria-label="Elapsed" className="font-mono text-[12.5px] whitespace-nowrap text-muted">
      {stopwatch(end - Date.parse(run.started_at))}
    </time>
  )
}

/** The log of a run, which grows while the run is in progress. */
export function RunLog({ run, height = 'h-64' }: { run: Run; height?: string }) {
  const { data: lines, error } = useRunLog(run)
  const entries = useMemo(
    () => (lines ?? []).map((line) => ({ key: line.sequence, time: timeOfDay(line.timestamp), level: line.level, text: line.message })),
    [lines],
  )
  return (
    <>
      <LogView label={`Log of run ${run.id}`} entries={entries} height={height}>
        {lines ? lines.length === 0 && (run.status === 'running' ? 'Waiting for output…' : 'There is no log for this run.') : !error && 'Loading log…'}
      </LogView>
      {error && <ErrorLine>{error}</ErrorLine>}
    </>
  )
}

const frames: Record<Run['status'], string> = {
  running: 'border-emerald/30',
  succeeded: 'border-line',
  failed: 'border-red/35 bg-red/[0.03]',
  canceled: 'border-line',
}

/**
 * A run that the server has not accepted yet: the request is on its way, or the
 * user is still confirming their identity.
 */
export function RunQueued({ children = 'Waiting for the host to accept the run…' }: { children?: string }) {
  return (
    <section aria-label="Run progress" data-status="queued" className="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-xl border border-amber/30 bg-surface px-4 py-3 motion-safe:animate-rise">
      <QueuedPill />
      <p role="status" className="min-w-0 flex-1 text-[13px] text-muted">
        {children}
      </p>
    </section>
  )
}

interface ProgressProps {
  id: string
  /** Whether the log is visible before anybody asks for it. */
  log?: 'open' | 'closed'
}

/**
 * Progress of a run, to be shown next to what started it: running with a clock
 * and a bar that moves, then succeeded or failed. The log can be hidden.
 */
export function RunProgress({ id, log = 'open' }: ProgressProps) {
  const { run, error } = useRun(id)
  const [open, setOpen] = useState(log === 'open')
  return (
    <section aria-label="Run progress" data-status={run?.status} className={`rounded-xl border bg-surface p-4 transition-colors duration-300 ${run ? frames[run.status] : 'border-line'}`}>
      {error && <ErrorLine>{error}</ErrorLine>}
      {run && (
        <>
          <div role="status" className="flex flex-wrap items-center gap-x-3 gap-y-2">
            <RunPill status={run.status} />
            <div className="min-w-0 flex-1 basis-40">
              <b className="block truncate text-[13.5px] font-semibold">
                {run.title} <span className="font-mono text-[11.5px] font-normal text-faint">#{run.id}</span>
              </b>
              {run.summary && <span className={`block text-[12.5px] [overflow-wrap:anywhere] ${run.status === 'failed' ? 'text-rose' : 'text-muted'}`}>{run.summary}</span>}
            </div>
            <Elapsed run={run} />
            <button
              type="button"
              aria-expanded={open}
              onClick={() => setOpen(!open)}
              className="inline-flex touch-target items-center gap-1.5 rounded-md px-1.5 text-[12.5px] font-medium text-muted hover:text-ink"
            >
              <Icon name="terminal" className="size-[13px]" />
              {open ? 'Hide log' : 'Show log'}
            </button>
          </div>
          {run.status === 'running' && (
            <div className="mt-3">
              <Progress label={`${run.title} in progress`} />
            </div>
          )}
          {open && (
            <div className="mt-3 motion-safe:animate-rise">
              <RunLog run={run} height="h-56" />
            </div>
          )}
        </>
      )}
    </section>
  )
}

/** Everything that is known about a run. */
export function RunDrawer({ id, onClose }: { id: string; onClose: () => void }) {
  const { run, error } = useRun(id)
  return (
    <Drawer title={run?.title ?? 'Run'} subtitle={`#${id}`} status={run && <RunPill status={run.status} />} onClose={onClose}>
      {error && <ErrorLine>{error}</ErrorLine>}
      {run && (
        <>
          {run.summary && <p className={`mb-4 text-[13px] [overflow-wrap:anywhere] ${run.status === 'failed' ? 'text-rose' : 'text-muted'}`}>{run.summary}</p>}
          {run.status === 'running' && (
            <div className="mb-4">
              <Progress label={`${run.title} in progress`} />
            </div>
          )}
          <h3 className="section-label mb-2">Details</h3>
          <dl className="mb-5 grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px] [&>dd]:text-right [&>dd]:[overflow-wrap:anywhere] [&>dt]:text-faint">
            <dt>Run ID</dt>
            <dd className="font-mono text-xs">{run.id}</dd>
            <dt>Kind</dt>
            <dd>
              {runKindLabel(run.kind)} <span className="font-mono text-xs text-faint">{run.kind}</span>
            </dd>
            <dt>Target</dt>
            <dd className="font-mono text-xs">{run.target || '–'}</dd>
            <dt>Started by</dt>
            <dd>{run.actor}</dd>
            <dt>Commit</dt>
            <dd className="font-mono text-xs" title={run.commit_sha}>
              {run.commit_sha ? shortSha(run.commit_sha) : '–'}
            </dd>
            <dt>Started</dt>
            <dd>
              <time dateTime={run.started_at}>{dayAndTime(run.started_at)}</time>
            </dd>
            <dt>Finished</dt>
            <dd>
              {run.finished_at ? (
                <>
                  <time dateTime={run.finished_at}>{dayAndTime(run.finished_at)}</time>, after {duration(run.started_at, run.finished_at)}
                </>
              ) : (
                'In progress'
              )}
            </dd>
          </dl>
          <h3 className="section-label mb-2">Log</h3>
          <RunLog run={run} />
        </>
      )}
    </Drawer>
  )
}
