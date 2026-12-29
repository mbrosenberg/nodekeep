import { useState } from 'react'
import { Icon } from '../components/Icon'
import { Button, Notice, Pill } from '../components/ui'
import { useSync, type Sync } from '../lib/actions'
import { dayAndTime } from '../lib/format'
import { driftStatus, shortSha, syncStatus } from '../lib/git'
import { useLive } from '../lib/live'
import { useRun } from '../lib/useRun'
import { RunDrawer, RunPill } from './RunView'

export function SyncButton({ sync: { sync, syncing } }: { sync: Sync }) {
  return (
    <Button icon="sync" disabled={syncing} onClick={() => void sync()}>
      {syncing ? 'Syncing…' : 'Sync Git'}
    </Button>
  )
}

/** Result of the last sync that was started here. */
export function SyncResult({ sync: { failure, runId } }: { sync: Sync }) {
  if (failure) return <Notice tone="fail">{failure}</Notice>
  return runId ? <SyncRun id={runId} /> : null
}

function SyncRun({ id }: { id: string }) {
  const { run } = useRun(id)
  const [open, setOpen] = useState(false)
  if (!run) return null
  return (
    <>
      <div role="status" className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5 text-[12.5px] text-muted">
        <RunPill status={run.status} />
        <span className="min-w-0 [overflow-wrap:anywhere]">{run.summary || run.title}</span>
        <button type="button" onClick={() => setOpen(true)} className="font-semibold text-mint hover:underline">
          View run #{run.id}
        </button>
      </div>
      {open && <RunDrawer id={run.id} onClose={() => setOpen(false)} />}
    </>
  )
}

/** State of the configuration repository, in one line where there is room. */
export function GitBar() {
  const { git, gitError } = useLive()
  const sync = useSync()
  if (!git) return gitError ? <Notice tone="fail">{gitError}</Notice> : null
  if (git.sync_state === 'not_configured') {
    return <Notice tone="warn">No configuration repository is set up. Start nodekeep-agent with --config-repo to compare and apply stacks.</Notice>
  }
  const status = syncStatus(git)
  const drift = driftStatus(git.drift_count)
  return (
    <section aria-label="Desired state in Git" className="mb-4 flex flex-col gap-2.5 rounded-[14px] border border-line bg-surface px-4 py-3">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2.5">
        <span className="hidden size-[34px] shrink-0 place-items-center rounded-[10px] bg-emerald/15 text-mint sm:grid">
          <Icon name="git" />
        </span>
        <div className="min-w-0 flex-1 basis-60">
          <p className="flex min-w-0 items-center gap-2 text-[13.5px]">
            <b className="truncate font-semibold" title={git.repository}>
              {git.repository}
            </b>
            <span className="shrink-0 rounded-md border border-line-strong bg-raised px-1.5 py-0.5 font-mono text-[11px] text-muted">{git.branch}</span>
            {git.commit && (
              <span className="shrink-0 font-mono text-[12px] text-mint" title={git.commit.sha}>
                {shortSha(git.commit.sha)}
              </span>
            )}
          </p>
          <p className="mt-0.5 truncate text-[12px] text-faint">
            {git.synced_at ? `Synced ${dayAndTime(git.synced_at)}` : 'Not synced since the agent was started'}
            {git.commit && ` · ${git.commit.message}`}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Pill tone={status.tone}>{status.label}</Pill>
          <Pill tone={drift.tone}>{drift.label}</Pill>
          <SyncButton sync={sync} />
        </div>
      </div>
      {git.message && <p className="text-[12.5px] text-rose [overflow-wrap:anywhere]">{git.message}</p>}
      <SyncResult sync={sync} />
    </section>
  )
}
