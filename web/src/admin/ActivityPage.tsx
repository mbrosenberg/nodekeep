import { useState } from 'react'
import { runKinds, runStatuses } from '../lib/runs'
import { AuditCard, RunsCard, type RunFilter } from './history'
import { PageHeader } from './PageHeader'

function Choice({ label, all, options, value, onChange }: { label: string; all: string; options: Record<string, string>; value: string; onChange: (value: string) => void }) {
  return (
    <select
      aria-label={label}
      value={value}
      onChange={(event) => onChange(event.target.value)}
      className={`h-[28px] rounded-lg border bg-surface px-2 text-xs font-medium ${value ? 'border-mint/45 text-ink' : 'border-line-strong text-muted'}`}
    >
      <option value="">{all}</option>
      {Object.entries(options).map(([key, name]) => (
        <option key={key} value={key}>
          {name}
        </option>
      ))}
    </select>
  )
}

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
              <Choice label="Kind of run" all="All kinds" options={runKinds} value={filter.kind} onChange={(kind) => setFilter({ ...filter, kind })} />
              <Choice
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
