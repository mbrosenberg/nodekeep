import type { ReactNode } from 'react'
import { Link } from '../components/Link'
import { Card, Empty, ErrorLine, Notice, Pill } from '../components/ui'
import { useSync } from '../lib/actions'
import { dayAndTime } from '../lib/format'
import { driftStatus, runningContainers, stackStatus, syncStatus } from '../lib/git'
import { useLive } from '../lib/live'
import { useStacks } from '../lib/useStacks'
import { SyncButton, SyncResult } from './GitBar'
import { PageHeader } from './PageHeader'
import { PlannedItems, type PlannedItem } from './PlannedItems'

// Matches the roadmap in docs/architecture/overview.md.
const planned: PlannedItem[] = [
  { title: 'Secrets', detail: 'Values will stay in OpenBao. Nodekeep will show where they are used, and never what they are.', milestone: 'M3' },
  { title: 'Backups', detail: 'Snapshots with restic, and regular tests that they can be restored.', milestone: 'M4' },
]

function Fact({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[104px_minmax(0,1fr)] gap-3 border-b border-line px-4 py-2.5 text-[13px] last:border-b-0">
      <dt className="text-faint">{name}</dt>
      <dd className="[overflow-wrap:anywhere]">{children}</dd>
    </div>
  )
}

function RepositoryCard() {
  const { git, gitError } = useLive()
  const sync = useSync()
  const configured = git && git.sync_state !== 'not_configured'
  return (
    <Card title="Configuration repository" actions={configured && <SyncButton sync={sync} />}>
      {gitError && <ErrorLine>{gitError}</ErrorLine>}
      {!git && !gitError && <Empty>Loading the repository…</Empty>}
      {git && !configured && (
        <p className="px-4 py-5 text-[13px] text-muted">
          No repository is set up. Clone it on the host and start nodekeep-agent with <code className="font-mono text-ink">--config-repo</code>. The
          deployment guide explains the layout.
        </p>
      )}
      {configured && (
        <>
          <dl>
            <Fact name="Repository">
              <span className="font-mono text-xs">{git.repository}</span>
            </Fact>
            <Fact name="Branch">
              <span className="font-mono text-xs">{git.branch}</span>
            </Fact>
            <Fact name="Commit">
              {git.commit ? (
                <>
                  <span className="block font-medium">{git.commit.message}</span>
                  <span className="mt-0.5 block font-mono text-[11.5px] text-mint">{git.commit.sha}</span>
                  <span className="mt-0.5 block text-[12px] text-faint">
                    {git.commit.author}, <time dateTime={git.commit.timestamp}>{dayAndTime(git.commit.timestamp)}</time>
                  </span>
                </>
              ) : (
                'Unknown'
              )}
            </Fact>
            <Fact name="Sync">
              <span className="flex flex-wrap items-center gap-2">
                <Pill tone={syncStatus(git).tone}>{syncStatus(git).label}</Pill>
                <span className="text-[12px] text-faint">
                  {git.synced_at ? <time dateTime={git.synced_at}>{dayAndTime(git.synced_at)}</time> : 'Not since the agent was started'}
                </span>
              </span>
              {git.message && <span className="mt-1.5 block text-[12.5px] text-rose">{git.message}</span>}
            </Fact>
          </dl>
          <div className="px-4 pb-3 empty:hidden [&>*]:mt-3">
            <SyncResult sync={sync} />
          </div>
        </>
      )}
    </Card>
  )
}

function StacksSummary() {
  const { git } = useLive()
  const { data, error } = useStacks()
  const drift = git && driftStatus(git.drift_count)
  return (
    <Card title="Managed stacks" note={data && `${data.stacks.length} in the repository`} actions={drift && data && data.stacks.length > 0 && <Pill tone={drift.tone}>{drift.label}</Pill>}>
      {error && <ErrorLine>{error}</ErrorLine>}
      {!data && !error && <Empty>Loading stacks…</Empty>}
      {data?.stacks.length === 0 && <Empty>The repository contains no stacks.</Empty>}
      <ul>
        {data?.stacks.map((stack) => {
          const status = stackStatus(stack)
          return (
            <li key={stack.name} className="flex items-center gap-3 border-b border-line px-4 py-2.5">
              <div className="min-w-0 flex-1">
                <b className="block truncate text-[13px] font-semibold">{stack.name}</b>
                <span className="block truncate text-[11.5px] text-faint">{runningContainers(stack)}</span>
              </div>
              <Pill tone={status.tone}>{status.label}</Pill>
            </li>
          )
        })}
      </ul>
      <p className="px-4 py-3 text-[13px]">
        <Link href="/admin/apps" className="font-semibold text-mint hover:underline">
          Review and apply stacks
        </Link>
      </p>
    </Card>
  )
}

export function PlatformPage() {
  const { git } = useLive()
  return (
    <>
      <PageHeader title="Platform">The configuration of this server, kept in Git. Every change is a commit that you can review.</PageHeader>
      {git?.drift_count === null && git.sync_state !== 'not_configured' && git.commit && (
        <Notice tone="warn">The host agent cannot reach Docker, so nobody knows whether the containers match the repository.</Notice>
      )}
      <div className="mb-6 grid items-start gap-4 xl:grid-cols-2">
        <RepositoryCard />
        <StacksSummary />
      </div>
      <h2 className="section-label mb-1">Not available yet</h2>
      <p className="mb-3 text-[13px] text-muted">Nodekeep does not check or manage any of this yet.</p>
      <PlannedItems items={planned} />
    </>
  )
}
