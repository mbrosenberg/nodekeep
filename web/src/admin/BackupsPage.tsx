import { useState, type ReactNode } from 'react'
import { startBackup, startRestoreTest, type BackupSnapshot, type BackupsStatus } from '../api/client'
import { Cell, Row, Table, type Column } from '../components/Table'
import { Address, Button, Card, Empty, FilterField, Headline, Message, Notice, Pill } from '../components/ui'
import { useStartJob } from '../lib/actions'
import { matches } from '../lib/filter'
import { ago, count, dayAndTime, milliseconds, size } from '../lib/format'
import { backupsState, useBackups } from '../lib/maintenance'
import type { Tone } from '../lib/tones'
import { JobProgress } from './JobProgress'
import { Page } from './Page'

/** Snapshots that are shown at first. */
const PAGE = 10

function SnapshotID({ id }: { id: string }) {
  return (
    <span className="font-mono text-xs" title={id}>
      {id.slice(0, 8)}
    </span>
  )
}

interface OutcomeProps {
  title: string
  tone: Tone
  headline: string
  action: ReactNode
  children: ReactNode
}

/** The last result of one kind of work, with the button that does it again. */
function Outcome({ title, tone, headline, action, children }: OutcomeProps) {
  return (
    <section aria-label={title} className="flex min-w-0 flex-col rounded-xl border border-line bg-surface p-4 lg:p-6">
      <h2 className="text-[13px] font-semibold">{title}</h2>
      <Headline tone={tone}>{headline}</Headline>
      <p className="mt-1 text-[12.5px] text-faint [overflow-wrap:anywhere]">{children}</p>
      <div className="mt-auto pt-5">{action}</div>
    </section>
  )
}

const columns: Column[] = [
  { title: 'Snapshot', width: 'w-[14%]' },
  { title: 'Created', width: 'w-[17%]' },
  { title: 'Host', width: 'w-[20%]' },
  { title: 'Paths', width: 'w-[21%]' },
  { title: 'Tags' },
  { title: 'Size', width: 'w-[11%]', right: true },
]

function SnapshotRow({ snapshot }: { snapshot: BackupSnapshot }) {
  return (
    <Row>
      <Cell label="Snapshot" place="title">
        <SnapshotID id={snapshot.id} />
      </Cell>
      <Cell label="Created">
        <time dateTime={snapshot.created_at} className="text-[12.5px]">
          {dayAndTime(snapshot.created_at)}
        </time>
      </Cell>
      <Cell label="Host">
        <span className="block truncate font-mono text-xs text-muted" title={snapshot.hostname}>
          {snapshot.hostname}
        </span>
      </Cell>
      <Cell label="Paths">
        <span className="font-mono text-xs text-muted [overflow-wrap:anywhere]">{snapshot.paths.join(', ')}</span>
      </Cell>
      <Cell label="Tags">
        <span className="text-[12.5px] text-muted [overflow-wrap:anywhere]">{snapshot.tags.join(', ') || '–'}</span>
      </Cell>
      <Cell label="Size" place="status">
        <span className="block font-mono text-xs whitespace-nowrap lg:text-right">{snapshot.size_bytes === null ? '–' : size(snapshot.size_bytes)}</span>
      </Cell>
    </Row>
  )
}

function Snapshots({ backups, query }: { backups: BackupsStatus; query: string }) {
  const [all, setAll] = useState(false)
  const shown = backups.snapshots.filter(({ id, hostname, tags, paths }) => matches(query, [id, hostname, ...tags, ...paths]))
  // Without access to the repository, nobody knows what it contains.
  if (shown.length === 0 && backups.observed_at === null) return null
  return (
    <Card title="Snapshots" note={`${count(backups.snapshot_count, 'snapshot')} in the repository, latest first`}>
      {shown.length === 0 ? (
        <Empty>{backups.snapshots.length === 0 ? 'The repository contains no snapshots yet.' : 'No snapshot matches the filter.'}</Empty>
      ) : (
        <Table label="Snapshots" columns={columns}>
          {shown.slice(0, all ? undefined : PAGE).map((snapshot) => (
            <SnapshotRow key={snapshot.id} snapshot={snapshot} />
          ))}
        </Table>
      )}
      {!all && shown.length > PAGE && (
        <div className="border-t border-line/70 p-3 text-center">
          <Button onClick={() => setAll(true)}>Show all {shown.length}</Button>
        </div>
      )}
    </Card>
  )
}

function Schedule({ children }: { children: string }) {
  return children || <span className="text-faint">not configured</span>
}

/** Backups with restic, and the proof that they can be restored. */
export function BackupsPage() {
  const { data: backups, error } = useBackups()
  const backup = useStartJob('backup.run')
  const test = useStartJob('backup.restore_test')
  const [latest, setLatest] = useState<'backup' | 'test'>('backup')
  const [query, setQuery] = useState('')
  const state = backups && backupsState(backups)
  const configured = backups !== undefined && backups.status !== 'not_configured'
  const begin = (job: 'backup' | 'test') => {
    setLatest(job)
    void (job === 'test' ? test.start(startRestoreTest) : backup.start(startBackup))
  }
  const disabled = !configured || backups.status === 'unavailable' || backup.busy || test.busy
  // The field is only there for a long list. What was entered must not filter a list that has none.
  const filterable = configured && backups.snapshots.length > PAGE
  const last = backups?.last_backup
  const proof = backups?.last_restore_test
  return (
    <Page
      title="Backups"
      meta={state && state.tone !== 'ok' && <Pill tone={state.tone}>{state.label}</Pill>}
      actions={filterable && <FilterField placeholder="Filter snapshots…" value={query} onChange={setQuery} />}
    >
      {error && <Notice tone="fail">{error}</Notice>}
      {!backups && !error && <Empty>Loading backups…</Empty>}
      {backups?.status === 'not_configured' && (
        <Notice tone="warn">
          Nodekeep does not know a repository. Start nodekeep-agent with <code className="font-mono text-ink">--restic-repository</code> to make and test backups.
          The deployment guide explains how.
        </Notice>
      )}
      {backups?.message && (
        <div className="mb-4 overflow-hidden rounded-xl border border-amber/30">
          <Message>{backups.message}</Message>
        </div>
      )}
      {backups && (
        <>
          <div className="grid gap-4 md:grid-cols-2">
            <Outcome
              title="Last backup"
              tone={!last ? 'muted' : last.status === 'failed' ? 'fail' : 'ok'}
              headline={!last ? 'No backup yet' : `${last.status === 'failed' ? 'Failed' : 'Succeeded'} ${ago(last.finished_at)}`}
              action={
                <Button kind="primary" icon="backup" disabled={disabled} onClick={() => begin('backup')}>
                  {backup.busy ? 'Backing up…' : 'Run backup now'}
                </Button>
              }
            >
              {!last ? (
                'Run a backup to create the first snapshot.'
              ) : last.status === 'failed' ? (
                <span className="text-rose">{last.message}</span>
              ) : (
                <>
                  Snapshot <SnapshotID id={last.snapshot_id} /> · <time dateTime={last.finished_at}>{dayAndTime(last.finished_at)}</time>
                </>
              )}
            </Outcome>
            <Outcome
              title="Restore test"
              tone={!proof ? 'warn' : proof.status === 'failed' ? 'fail' : 'ok'}
              headline={!proof ? 'Never tested' : `${proof.status === 'failed' ? 'Failed' : 'Verified'} ${ago(proof.finished_at)}`}
              action={
                <Button icon="restart" disabled={disabled || backups.snapshot_count === 0} onClick={() => begin('test')}>
                  {test.busy ? 'Testing…' : 'Test restore'}
                </Button>
              }
            >
              {!proof ? (
                'Nobody knows yet whether the backups can be restored.'
              ) : proof.status === 'failed' ? (
                <span className="text-rose">{proof.message}</span>
              ) : (
                <>
                  {count(proof.verified_file_count, 'file')} verified in {milliseconds(proof.duration_ms)}, snapshot <SnapshotID id={proof.snapshot_id} />
                </>
              )}
            </Outcome>
          </div>
          <div className="mt-4 empty:hidden">
            <JobProgress job={test.busy || (latest === 'test' && !backup.busy) ? test : backup} />
          </div>
          {configured && (
            <>
              <p className="mt-4 mb-4 px-1 text-[12.5px] text-faint">
                Repository <Address>{backups.repository}</Address> · contains <span className="font-mono text-xs">{backups.paths.join(', ') || '–'}</span> · backups{' '}
                <Schedule>{backups.schedule.backup}</Schedule> · restore tests <Schedule>{backups.schedule.restore_test}</Schedule>
              </p>
              <Snapshots backups={backups} query={filterable ? query.trim().toLowerCase() : ''} />
            </>
          )}
        </>
      )}
    </Page>
  )
}
