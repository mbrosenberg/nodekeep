import type { AuditEvent, Run } from '../api/client'
import { Card, Empty, Pill } from '../components/ui'
import { dayAndTime, duration } from '../lib/format'
import type { Tone } from '../lib/tones'
import { useResource } from '../lib/useResource'

const REFRESH_MS = 30_000

const runTones: Record<Run['status'], Tone> = { running: 'info', succeeded: 'ok', failed: 'fail', canceled: 'muted' }
const outcomeTones: Record<AuditEvent['outcome'], Tone> = { success: 'ok', denied: 'warn', failure: 'fail' }

function capitalize(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1)
}

function filterBy<T>(items: T[], query: string, text: (item: T) => string[]): T[] {
  return items.filter((item) => text(item).some((value) => value.toLowerCase().includes(query)))
}

function ErrorLine({ children }: { children: string }) {
  return (
    <p role="alert" className="px-4 py-3 text-[13px] text-rose">
      {children}
    </p>
  )
}

export function RunsCard({ limit, query }: { limit: number; query: string }) {
  const { data, error } = useResource(`/api/v1/admin/runs?limit=${limit}`, REFRESH_MS)
  const runs = filterBy(data?.runs ?? [], query, (run) => [run.title, run.kind, run.status, run.initiator, run.summary])
  return (
    <Card title="Runs" note="Newest first">
      {error && <ErrorLine>{error}</ErrorLine>}
      {!data && !error && <Empty>Loading runs…</Empty>}
      {data && runs.length === 0 && <Empty>{query ? 'Nothing matches the filter.' : 'Nothing has run yet. Runs arrive with M2.'}</Empty>}
      <ul>
        {runs.map((run) => (
          <li key={run.id} className="flex items-center gap-3 border-b border-line px-4 py-2.5 last:border-b-0">
            <div className="min-w-0 flex-1">
              <b className="block truncate text-[13px] font-semibold">
                {run.title} <span className="font-mono text-[11.5px] font-normal text-faint">#{run.id}</span>
              </b>
              <span className="block truncate text-[11.5px] text-faint">
                {run.summary && `${run.summary} · `}
                {run.initiator}
              </span>
            </div>
            <div className="hidden text-right text-[11.5px] whitespace-nowrap text-faint sm:block">
              {dayAndTime(run.started_at)}
              <span className="block">{run.finished_at ? duration(run.started_at, run.finished_at) : 'In progress'}</span>
            </div>
            <Pill tone={runTones[run.status]}>{capitalize(run.status)}</Pill>
          </li>
        ))}
      </ul>
    </Card>
  )
}

function Hash({ value }: { value: string }) {
  return (
    <span className="font-mono" title={value}>
      {value.slice(0, 12)}
    </span>
  )
}

export function AuditCard({ limit, query, hashes = false }: { limit: number; query: string; hashes?: boolean }) {
  const { data, error } = useResource(`/api/v1/admin/audit?limit=${limit}`, REFRESH_MS)
  const events = filterBy(data?.events ?? [], query, (event) => [event.actor, event.action, event.target, event.outcome, event.detail])
  return (
    <Card
      title="Audit log"
      note="Newest first"
      actions={data && <Pill tone={data.verified ? 'ok' : 'fail'}>{data.verified ? 'Hashes verified' : 'Hash mismatch'}</Pill>}
    >
      {error && <ErrorLine>{error}</ErrorLine>}
      {!data && !error && <Empty>Loading audit events…</Empty>}
      {data && events.length === 0 && <Empty>{query ? 'Nothing matches the filter.' : 'No events yet.'}</Empty>}
      <ul>
        {events.map((event) => (
          <li key={event.sequence} className="flex items-center gap-3 border-b border-line px-4 py-2.5 last:border-b-0">
            <div className="min-w-0 flex-1">
              <b className="block truncate text-[13px] font-semibold">
                <span className="font-mono text-[12.5px]">{event.action}</span>{' '}
                <span className="font-normal text-muted">{event.target}</span>
              </b>
              <span className="block truncate text-[11.5px] text-faint">
                {event.actor}
                {event.detail && ` · ${event.detail}`}
              </span>
              {hashes && (
                <span className="block truncate text-[11px] text-faint">
                  #{event.sequence} <Hash value={event.prev_hash} /> → <Hash value={event.hash} />
                </span>
              )}
            </div>
            <span className="hidden text-[11.5px] whitespace-nowrap text-faint sm:block">{dayAndTime(event.occurred_at)}</span>
            <Pill tone={outcomeTones[event.outcome]}>{capitalize(event.outcome)}</Pill>
          </li>
        ))}
      </ul>
    </Card>
  )
}
