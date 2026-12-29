import { useState, type ReactNode } from 'react'
import type { AuditEvent, AuditEventList, Run } from '../api/client'
import { Button, Card, Empty, ErrorLine, Pill } from '../components/ui'
import { matches } from '../lib/filter'
import { capitalize, dayAndTime, duration } from '../lib/format'
import { useLive, useRunsVersion } from '../lib/live'
import { latestRun, runArea, type RunArea } from '../lib/runs'
import type { Tone } from '../lib/tones'
import { useResource } from '../lib/useResource'
import { RunDrawer, RunPill } from './RunView'

const REFRESH_MS = 30_000

/** Entries that a list shows before anybody asks for the rest. */
const PREVIEW = 12

const outcomeTones: Record<AuditEvent['outcome'], Tone> = { success: 'ok', denied: 'warn', failure: 'fail' }

/** The button under a list that shows the entries that were left out. */
function ShowAll({ total, onShow }: { total: number; onShow: () => void }) {
  return (
    <div className="border-t border-line/70 p-2.5 text-center">
      <Button kind="ghost" onClick={onShow}>
        Show all {total}
      </Button>
    </div>
  )
}

function filterBy<T>(items: T[], query: string, text: (item: T) => string[]): T[] {
  return items.filter((item) => matches(query, text(item)))
}

export interface RunFilter {
  kind: string
  status: '' | Run['status']
}

const anyRun: RunFilter = { kind: '', status: '' }

interface RunsProps {
  limit: number
  query: string
  filter?: RunFilter
  /** Shows only the runs of one part of the server. */
  area?: RunArea
  actions?: ReactNode
}

/** Recent runs. Selecting one shows its details and log. */
export function RunsCard({ limit, query, filter = anyRun, area, actions }: RunsProps) {
  const { runs: announced } = useLive()
  const parameters = new URLSearchParams({ limit: String(limit), ...(filter.kind && { kind: filter.kind }), ...(filter.status && { status: filter.status }) })
  const { data, error } = useResource(`/api/v1/admin/runs?${parameters.toString()}`, REFRESH_MS, useRunsVersion())
  const [selected, setSelected] = useState<string>()
  const [all, setAll] = useState(false)
  const inArea = (data?.runs ?? []).filter((run) => area === undefined || runArea(run.kind) === area)
  const runs = filterBy(inArea, query, (run) => [run.title, run.kind, run.target, run.status, run.actor, run.summary, run.commit_sha])
  const filtered = query !== '' || filter.kind !== '' || filter.status !== '' || area !== undefined
  return (
    <Card title="Runs" note="Newest first" actions={actions}>
      {error && <ErrorLine>{error}</ErrorLine>}
      {!data && !error && <Empty>Loading runs…</Empty>}
      {data && runs.length === 0 && <Empty>{filtered ? 'Nothing matches the filter.' : 'Nothing has run yet.'}</Empty>}
      <ul>
        {runs.slice(0, all ? undefined : PREVIEW).map((listed) => {
          const known = announced[listed.id]
          const run = known ? latestRun(listed, known) : listed
          return (
            <li key={run.id} className="relative flex min-h-[56px] items-center gap-3 border-b border-line/70 px-4 py-3 last:border-b-0 hover:bg-raised/60 lg:px-5">
              <div className="min-w-0 flex-1">
                {/* The button covers the whole row. */}
                <button
                  type="button"
                  aria-haspopup="dialog"
                  onClick={() => setSelected(run.id)}
                  className="block max-w-full truncate text-left text-[13px] font-semibold after:absolute after:inset-0"
                >
                  {run.title} <span className="font-mono text-[11.5px] font-normal text-faint">#{run.id}</span>
                </button>
                <span className="block truncate text-[11.5px] text-faint">
                  {run.summary && `${run.summary} · `}
                  {run.actor}
                </span>
              </div>
              <div className="hidden text-right text-[11.5px] whitespace-nowrap text-faint sm:block">
                {dayAndTime(run.started_at)}
                <span className="block">{run.finished_at ? duration(run.started_at, run.finished_at) : 'In progress'}</span>
              </div>
              <RunPill status={run.status} />
            </li>
          )
        })}
      </ul>
      {!all && runs.length > PREVIEW && <ShowAll total={runs.length} onShow={() => setAll(true)} />}
      {selected && <RunDrawer id={selected} onClose={() => setSelected(undefined)} />}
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

/** What the server has verified: the events it has returned, and now and then the whole log. */
function auditVerification({ verified, chain }: AuditEventList): { tone: Tone; label: string } {
  if (chain && !chain.verified) return { tone: 'fail', label: 'Log fails verification' }
  return verified ? { tone: 'ok', label: 'Hashes verified' } : { tone: 'fail', label: 'Hash mismatch' }
}

export function AuditCard({ limit, query, hashes = false }: { limit: number; query: string; hashes?: boolean }) {
  const { data, error } = useResource(`/api/v1/admin/audit?limit=${limit}`, REFRESH_MS, useRunsVersion())
  const events = filterBy(data?.events ?? [], query, (event) => [event.actor, event.action, event.target, event.outcome, event.detail])
  const [all, setAll] = useState(false)
  const verification = data && auditVerification(data)
  const chain = data?.chain
  return (
    <Card title="Audit log" note="Newest first" actions={verification && <Pill tone={verification.tone}>{verification.label}</Pill>}>
      {error && <ErrorLine>{error}</ErrorLine>}
      {/* The events below may all be intact: the damage can be in older ones. */}
      {chain && !chain.verified && (
        <ErrorLine>
          The check of the whole audit log on {dayAndTime(chain.checked_at)} failed after {chain.event_count} intact {chain.event_count === 1 ? 'event' : 'events'}.{' '}
          {chain.problem} Do not rely on the log until the cause is known.
        </ErrorLine>
      )}
      {!data && !error && <Empty>Loading audit events…</Empty>}
      {data && events.length === 0 && <Empty>{query ? 'Nothing matches the filter.' : 'No events yet.'}</Empty>}
      <ul>
        {events.slice(0, all ? undefined : PREVIEW).map((event) => (
          <li key={event.sequence} className="flex min-h-[56px] items-center gap-3 border-b border-line/70 px-4 py-3 last:border-b-0 lg:px-5">
            <div className="min-w-0 flex-1">
              <b className="block truncate text-[13px] font-semibold">
                <span className="font-mono text-[12.5px]">{event.action}</span>{' '}
                <span className="font-normal text-muted">{event.target}</span>
              </b>
              <span className="block truncate text-[11.5px] text-faint" title={event.detail || undefined}>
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
      {!all && events.length > PREVIEW && <ShowAll total={events.length} onShow={() => setAll(true)} />}
    </Card>
  )
}
