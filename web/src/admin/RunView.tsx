import { useMemo } from 'react'
import type { Run } from '../api/client'
import { Drawer } from '../components/Drawer'
import { LogView } from '../components/LogView'
import { ErrorLine, Pill } from '../components/ui'
import { dayAndTime, duration, timeOfDay } from '../lib/format'
import { shortSha } from '../lib/git'
import { runKinds, runStatuses, runTones } from '../lib/runs'
import { useRun, useRunLog } from '../lib/useRun'

export function RunPill({ status }: { status: Run['status'] }) {
  return <Pill tone={runTones[status]}>{runStatuses[status]}</Pill>
}

function RunLog({ run }: { run: Run }) {
  const { data: lines, error } = useRunLog(run)
  const entries = useMemo(
    () => (lines ?? []).map((line) => ({ key: line.sequence, time: timeOfDay(line.timestamp), level: line.level, text: line.message })),
    [lines],
  )
  return (
    <>
      <LogView label={`Log of run ${run.id}`} entries={entries} height="h-64">
        {lines ? lines.length === 0 && (run.status === 'running' ? 'Waiting for output…' : 'There is no log for this run.') : !error && 'Loading log…'}
      </LogView>
      {error && <ErrorLine>{error}</ErrorLine>}
    </>
  )
}

/** Progress of a run, to be shown next to what started it. */
export function RunProgress({ id }: { id: string }) {
  const { run, error } = useRun(id)
  return (
    <section aria-label="Run progress" className="rounded-xl border border-line-strong bg-surface p-3">
      {error && <ErrorLine>{error}</ErrorLine>}
      {run && (
        <>
          <div role="status" className="mb-2.5 flex items-center gap-2.5">
            <div className="min-w-0 flex-1">
              <b className="block truncate text-[13px] font-semibold">
                {run.title} <span className="font-mono text-[11.5px] font-normal text-faint">#{run.id}</span>
              </b>
              {run.summary && <span className="block text-[12px] text-muted [overflow-wrap:anywhere]">{run.summary}</span>}
            </div>
            <RunPill status={run.status} />
          </div>
          <RunLog run={run} />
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
          {run.summary && <p className="mb-3.5 text-[13px] text-muted [overflow-wrap:anywhere]">{run.summary}</p>}
          <h3 className="section-label mb-2">Details</h3>
          <dl className="mb-4 grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-[7px] text-[13px] [&>dd]:text-right [&>dd]:[overflow-wrap:anywhere] [&>dt]:text-faint">
            <dt>Run ID</dt>
            <dd className="font-mono text-xs">{run.id}</dd>
            <dt>Kind</dt>
            <dd>
              {runKinds[run.kind] ?? run.kind} <span className="font-mono text-xs text-faint">{run.kind}</span>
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
