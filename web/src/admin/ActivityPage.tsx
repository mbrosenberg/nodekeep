import { useState } from 'react'
import { FilterButtons, FilterField, LiveDot, Select } from '../components/ui'
import { useLive, useRunsVersion } from '../lib/live'
import { latestRun, runArea, runKinds, runStatuses, type RunArea } from '../lib/runs'
import { useResource } from '../lib/useResource'
import { AuditCard, RunsCard, type RunFilter } from './history'
import { Page, Section } from './Page'
import { RunProgress } from './RunView'

const REFRESH_MS = 15_000

const areas: { value: RunArea | 'all'; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'apps', label: 'Apps' },
  { value: 'platform', label: 'Platform' },
  { value: 'security', label: 'Security' },
]

/**
 * What runs right now, each with its clock and its log. Runs that started
 * before the page was opened are asked for, and the others arrive as events.
 */
function LiveRuns({ area }: { area: RunArea | 'all' }) {
  const { runs: announced } = useLive()
  const { data } = useResource('/api/v1/admin/runs?limit=20&status=running', REFRESH_MS, useRunsVersion())
  const known = new Map((data?.runs ?? []).map((run) => [run.id, run]))
  for (const run of Object.values(announced)) known.set(run.id, latestRun(known.get(run.id), run))
  const running = [...known.values()]
    .filter((run) => run.status === 'running' && (area === 'all' || runArea(run.kind) === area))
    .sort((a, b) => b.started_at.localeCompare(a.started_at))
  if (running.length === 0) return null
  return (
    <Section
      title="Live"
      note={
        <span className="inline-flex items-center gap-2">
          <LiveDot />
          {running.length} in progress
        </span>
      }
    >
      <div className="flex flex-col gap-3">
        {running.map((run) => (
          <RunProgress key={run.id} id={run.id} log="closed" />
        ))}
      </div>
    </Section>
  )
}

/** What Nodekeep does and did, and who asked for it. Each audit event contains the hash of the one before it, so later changes are noticeable. */
export function ActivityPage() {
  const [filter, setFilter] = useState<RunFilter>({ kind: '', status: '' })
  const [area, setArea] = useState<RunArea | 'all'>('all')
  const [query, setQuery] = useState('')
  const needle = query.trim().toLowerCase()
  return (
    <Page title="Activity" actions={<FilterField placeholder="Filter runs and audit events…" value={query} onChange={setQuery} />}>
      <div className="mb-4">
        <FilterButtons label="Filter runs by area" options={areas} value={area} onChange={setArea} />
      </div>
      <LiveRuns area={area} />
      <div className="mt-7 grid items-start gap-4 first:mt-0 xl:grid-cols-2">
        <RunsCard
          limit={100}
          query={needle}
          filter={filter}
          area={area === 'all' ? undefined : area}
          actions={
            <>
              <Select label="Kind of run" all="All kinds" options={runKinds} value={filter.kind} onChange={(kind) => setFilter({ ...filter, kind })} />
              <Select
                label="Status of run"
                all="All statuses"
                options={runStatuses}
                value={filter.status}
                onChange={(status) => setFilter({ ...filter, status: status as RunFilter['status'] })}
              />
            </>
          }
        />
        <AuditCard limit={100} query={needle} hashes />
      </div>
    </Page>
  )
}
