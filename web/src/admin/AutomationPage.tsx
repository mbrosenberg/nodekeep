import { useState, type ReactNode } from 'react'
import { applyUpdates, startBackup, startRestoreTest, type BackupSnapshot, type BackupsStatus, type PackageUpdate, type UpdatesStatus } from '../api/client'
import { Cell, Row, Table, type Column } from '../components/Table'
import { Button, Card, Empty, ErrorLine, Fact, Message, Notice, Pill } from '../components/ui'
import { useStartJob } from '../lib/actions'
import { matches } from '../lib/filter'
import { count, dayAndTime, milliseconds, size } from '../lib/format'
import { backupsState, updatesState, useBackups, useUpdates } from '../lib/maintenance'
import { useStepUp, useStepUpFailed } from '../lib/stepUp'
import { useResource } from '../lib/useResource'
import { JobProgress } from './JobProgress'
import { PageHeader } from './PageHeader'
import { RunPill } from './RunView'
import { StepUpBadge } from './StepUpBadge'
import { StepUpModal } from './StepUpModal'

/** Snapshots and packages that are shown at first. */
const PAGE = 10

function Schedule({ children }: { children: string }) {
  return children || <span className="text-faint">Not configured</span>
}

function Outcome({ status, finishedAt, children }: { status: 'succeeded' | 'failed'; finishedAt: string; children: ReactNode }) {
  return (
    <>
      <span className="flex flex-wrap items-center gap-2">
        <RunPill status={status} />
        <time dateTime={finishedAt} className="text-[12px] text-faint">
          {dayAndTime(finishedAt)}
        </time>
      </span>
      <span className={`mt-1.5 block text-[12.5px] ${status === 'succeeded' ? 'text-muted' : 'text-rose'}`}>{children}</span>
    </>
  )
}

function SnapshotID({ id }: { id: string }) {
  return (
    <span className="font-mono text-xs" title={id}>
      {id.slice(0, 8)}
    </span>
  )
}

function BackupFacts({ backups }: { backups: BackupsStatus }) {
  const { last_backup: backup, last_restore_test: test, schedule } = backups
  return (
    <div className="grid border-b border-line lg:grid-cols-2 lg:divide-x lg:divide-line">
      <dl className="max-lg:border-b max-lg:border-line">
        <Fact name="Repository">
          <span className="font-mono text-xs">{backups.repository}</span>
        </Fact>
        <Fact name="Contains">
          <span className="font-mono text-xs">{backups.paths.join(', ') || '–'}</span>
        </Fact>
        <Fact name="Backups">
          <Schedule>{schedule.backup}</Schedule>
        </Fact>
        <Fact name="Restore tests">
          <Schedule>{schedule.restore_test}</Schedule>
        </Fact>
      </dl>
      <dl>
        <Fact name="Last backup">
          {backup ? (
            <Outcome status={backup.status} finishedAt={backup.finished_at}>
              {backup.status === 'failed' ? (
                backup.message
              ) : (
                <>
                  Snapshot <SnapshotID id={backup.snapshot_id} />
                </>
              )}
            </Outcome>
          ) : (
            <span className="text-faint">There is none yet</span>
          )}
        </Fact>
        <Fact name="Last restore test">
          {test ? (
            <Outcome status={test.status} finishedAt={test.finished_at}>
              {test.status === 'failed' ? (
                test.message
              ) : (
                <>
                  {count(test.verified_file_count, 'file')} verified in {milliseconds(test.duration_ms)}, snapshot <SnapshotID id={test.snapshot_id} />
                </>
              )}
            </Outcome>
          ) : (
            <span className="text-amber">Nobody knows yet whether the backups can be restored</span>
          )}
        </Fact>
      </dl>
    </div>
  )
}

const snapshotColumns: Column[] = [
  { title: 'Snapshot', width: 'w-[14%]' },
  { title: 'Created', width: 'w-[16%]' },
  { title: 'Host', width: 'w-[20%]' },
  { title: 'Paths', width: 'w-[21%]' },
  { title: 'Tags' },
  { title: 'Size', width: 'w-[11%]', right: true },
]

function SnapshotRow({ snapshot }: { snapshot: BackupSnapshot }) {
  return (
    <Row>
      <Cell label="Snapshot">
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
      <Cell label="Size">
        <span className="block font-mono text-xs whitespace-nowrap lg:text-right">{snapshot.size_bytes === null ? '–' : size(snapshot.size_bytes)}</span>
      </Cell>
    </Row>
  )
}

function ShowAll({ total, onClick }: { total: number; onClick: () => void }) {
  return (
    <div className="border-t border-line p-3 text-center">
      <Button onClick={onClick}>Show all {total}</Button>
    </div>
  )
}

function Snapshots({ backups, query }: { backups: BackupsStatus; query: string }) {
  const [all, setAll] = useState(false)
  const shown = backups.snapshots.filter(({ id, hostname, tags, paths }) => matches(query, [id, hostname, ...tags, ...paths]))
  if (shown.length === 0) {
    // Without access to the repository, nobody knows what it contains.
    if (backups.observed_at === null) return null
    return <Empty>{backups.snapshots.length === 0 ? 'The repository contains no snapshots yet.' : 'No snapshot matches the filter.'}</Empty>
  }
  return (
    <>
      <h3 className="section-label px-4 pt-3.5 pb-1">
        Recent snapshots <span className="font-normal tracking-normal normal-case">({count(backups.snapshot_count, 'snapshot')} in total)</span>
      </h3>
      <Table label="Recent snapshots" columns={snapshotColumns}>
        {shown.slice(0, all ? undefined : PAGE).map((snapshot) => (
          <SnapshotRow key={snapshot.id} snapshot={snapshot} />
        ))}
      </Table>
      {!all && shown.length > PAGE && <ShowAll total={shown.length} onClick={() => setAll(true)} />}
    </>
  )
}

function BackupsCard({ query }: { query: string }) {
  const { data: backups, error } = useBackups()
  const backup = useStartJob('backup.run')
  const test = useStartJob('backup.restore_test')
  const [latest, setLatest] = useState<'backup' | 'test'>('backup')
  const state = backups && backupsState(backups)
  const configured = backups && backups.status !== 'not_configured'
  const begin = (job: 'backup' | 'test') => {
    setLatest(job)
    void (job === 'test' ? test.start(startRestoreTest) : backup.start(startBackup))
  }
  const disabled = !configured || backups.status === 'unavailable' || backup.busy || test.busy
  return (
    <Card
      title="Backups & restore verification"
      note="restic"
      actions={
        <>
          {state && <Pill tone={state.tone}>{state.label}</Pill>}
          <Button disabled={disabled || backups.snapshot_count === 0} onClick={() => begin('test')}>
            {test.busy ? 'Testing…' : 'Test restore'}
          </Button>
          <Button kind="primary" icon="disk" disabled={disabled} onClick={() => begin('backup')}>
            {backup.busy ? 'Backing up…' : 'Run backup'}
          </Button>
        </>
      }
    >
      <JobProgress job={test.busy || (latest === 'test' && !backup.busy) ? test : backup} />
      {error && <ErrorLine>{error}</ErrorLine>}
      {!backups && !error && <Empty>Loading backups…</Empty>}
      {backups?.status === 'not_configured' && (
        <p className="px-4 py-5 text-[13px] text-muted">
          Nodekeep does not know a repository. Start nodekeep-agent with <code className="font-mono text-ink">--restic-repository</code> to make and test backups.
          The deployment guide explains how.
        </p>
      )}
      {backups?.message && <Message>{backups.message}</Message>}
      {configured && (
        <>
          <BackupFacts backups={backups} />
          <Snapshots backups={backups} query={query} />
        </>
      )}
    </Card>
  )
}

const updateColumns: Column[] = [
  { title: 'Package', width: 'w-[22%]' },
  { title: 'Installed → available', width: 'w-[36%]' },
  { title: 'Origin' },
  { title: 'Kind', width: 'w-[13%]', right: true },
]

function UpdateRow({ update }: { update: PackageUpdate }) {
  return (
    <Row>
      <Cell>
        <b className="font-mono text-[12.5px] font-semibold [overflow-wrap:anywhere]">{update.package}</b>
      </Cell>
      <Cell label="Installed → available" wide>
        <span className="font-mono text-xs [overflow-wrap:anywhere]">
          <span className="text-muted">{update.current_version}</span> → <span className="text-mint">{update.candidate_version}</span>
        </span>
      </Cell>
      <Cell label="Origin" wide>
        <span className="text-[12.5px] text-muted [overflow-wrap:anywhere]">{update.origin || '–'}</span>
      </Cell>
      <Cell>
        <div className="lg:text-right">
          <Pill tone={update.security ? 'warn' : 'muted'}>{update.security ? 'Security' : 'Regular'}</Pill>
        </div>
      </Cell>
    </Row>
  )
}

function Packages({ updates, query }: { updates: UpdatesStatus; query: string }) {
  const [all, setAll] = useState(false)
  const shown = updates.updates.filter((update) => matches(query, [update.package, update.origin]))
  if (updates.last_checked_at === null) return null
  if (shown.length === 0) return <Empty>{updates.updates.length === 0 ? 'No updates are pending.' : 'No package matches the filter.'}</Empty>
  return (
    <>
      <Table label="Pending updates" columns={updateColumns}>
        {shown.slice(0, all ? undefined : PAGE).map((update) => (
          <UpdateRow key={update.package} update={update} />
        ))}
      </Table>
      {!all && shown.length > PAGE && <ShowAll total={shown.length} onClick={() => setAll(true)} />}
    </>
  )
}

function UpdateFacts({ updates }: { updates: UpdatesStatus }) {
  const { total_count: total, security_count: security, held_back_count: heldBack, last_checked_at: checkedAt, schedule } = updates
  return (
    <div className="grid border-b border-line lg:grid-cols-2 lg:divide-x lg:divide-line">
      <dl className="max-lg:border-b max-lg:border-line">
        <Fact name="Pending">
          {checkedAt === null ? 'Unknown' : `${count(total, 'update')}, ${security} for security`}
          {heldBack > 0 && (
            <span className="mt-0.5 block text-[12px] text-faint">
              Nodekeep does not install {count(heldBack, 'more update')}: on hold, or other packages would have to be added or removed.
            </span>
          )}
        </Fact>
        <Fact name="Last checked">{checkedAt === null ? 'Never' : <time dateTime={checkedAt}>{dayAndTime(checkedAt)}</time>}</Fact>
      </dl>
      <dl>
        <Fact name="Updates">
          <Schedule>{schedule.updates}</Schedule>
        </Fact>
        <Fact name="Reboots">
          <Schedule>{schedule.reboot}</Schedule>
        </Fact>
      </dl>
    </div>
  )
}

function UpdatesCard({ query, onApply }: { query: string; onApply: () => void }) {
  const { data: updates, error } = useUpdates()
  const job = useStartJob('updates.apply')
  const { request, run } = useStepUp()
  // A step-up can happen between any two of these.
  const { data: me } = useResource('/api/v1/me', undefined, `${job.runId} ${job.busy}`)
  const state = updates && updatesState(updates)
  const usable = updates !== undefined && updates.status !== 'unavailable'
  return (
    <Card
      title="Host updates"
      note="apt"
      actions={
        <>
          {updates?.reboot_required && <Pill tone="warn">Reboot required</Pill>}
          {state && <Pill tone={state.tone}>{state.label}</Pill>}
          {usable && <StepUpBadge key={me?.step_up_valid_until} validUntil={me?.step_up_valid_until} />}
          <Button
            kind="primary"
            icon="lock"
            disabled={!usable || job.busy}
            onClick={() => {
              onApply()
              void job.start(() => run(applyUpdates))
            }}
          >
            {job.busy ? 'Applying…' : 'Apply OS updates'}
          </Button>
        </>
      }
    >
      <JobProgress job={job} />
      {error && <ErrorLine>{error}</ErrorLine>}
      {!updates && !error && <Empty>Loading updates…</Empty>}
      {updates?.message && <Message>{updates.message}</Message>}
      {updates && (usable || updates.last_checked_at !== null) && (
        <>
          <UpdateFacts updates={updates} />
          <Packages updates={updates} query={query} />
        </>
      )}
      {usable && (
        <p className="border-t border-line px-4 py-3 text-[12.5px] text-faint">
          Applying updates downloads the package lists first and can restart services. Nodekeep never reboots the host.
        </p>
      )}
      {request && <StepUpModal key={request.id} request={request} />}
    </Card>
  )
}

export function AutomationPage({ query }: { query: string }) {
  const [failed, forgetFailure] = useStepUpFailed()
  return (
    <>
      <PageHeader title="Automation">
        Backups that are proven to work, and updates of the host. The schedules come from the host agent’s configuration; Nodekeep shows them, but does not start
        anything by itself.
      </PageHeader>
      {failed && <Notice tone="fail">Your identity was not confirmed, so no updates were applied.</Notice>}
      <div className="grid gap-4">
        <BackupsCard query={query} />
        <UpdatesCard query={query} onApply={forgetFailure} />
      </div>
    </>
  )
}
