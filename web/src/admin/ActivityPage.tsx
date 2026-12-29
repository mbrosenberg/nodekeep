import { useState } from 'react'
import { Select } from '../components/ui'
import { runKinds, runStatuses } from '../lib/runs'
import { AuditCard, RunsCard, type RunFilter } from './history'
import { PageHeader } from './PageHeader'

export function ActivityPage({ query }: { query: string }) {
  const [filter, setFilter] = useState<RunFilter>({ kind: '', status: '' })
  return (
    <>
      <PageHeader title="Activity">
        What Nodekeep did and who asked for it. Each audit event contains the hash of the one before it, so later changes are noticeable.
      </PageHeader>
      <div className="grid items-start gap-4 xl:grid-cols-2">
        <RunsCard
          limit={100}
          query={query}
          filter={filter}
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
        <AuditCard limit={100} query={query} hashes />
      </div>
    </>
  )
}
