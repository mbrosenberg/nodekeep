import { Link } from '../components/Link'
import { Address, Card, Empty, ErrorLine, Fact, Notice, Pill } from '../components/ui'
import { useSync } from '../lib/actions'
import { containerStatus, platformStack } from '../lib/containers'
import { dayAndTime } from '../lib/format'
import { driftStatus, runningContainers, stackStatus, syncStatus } from '../lib/git'
import { useLive } from '../lib/live'
import { useStacks } from '../lib/useStacks'
import { SyncButton, SyncResult } from './GitBar'
import { PageHeader } from './PageHeader'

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
              <Address>{git.repository}</Address>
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

/** The services that Nodekeep relies on. Their containers may have any name. */
function PlatformStackCard() {
  const { containers: list, containersError: error } = useLive()
  const services = list?.docker_available ? platformStack(list.containers) : []
  const running = services.filter(({ container }) => container && containerStatus(container).tone === 'ok').length
  return (
    <Card
      title="Platform stack"
      note="Services that Nodekeep relies on"
      actions={services.length > 0 && <Pill tone={running === services.length ? 'ok' : 'warn'}>{`${running} of ${services.length} running`}</Pill>}
    >
      {error && <ErrorLine>{error}</ErrorLine>}
      {!list && !error && <Empty>Loading containers…</Empty>}
      {list && !list.docker_available && <Empty>The host agent cannot reach Docker.</Empty>}
      {services.length > 0 && (
        <ul className="grid sm:grid-cols-2 xl:grid-cols-5">
          {services.map(({ name, role, container }) => {
            const status = container ? containerStatus(container) : { tone: 'muted' as const, label: 'Not found' }
            return (
              <li key={name} className="flex min-w-0 items-center gap-3 border-b border-line px-4 py-3 last:border-b-0 xl:flex-col xl:items-start xl:gap-2 xl:border-r xl:border-b-0 xl:last:border-r-0">
                <div className="min-w-0 flex-1 xl:w-full">
                  <b className="block truncate text-[13px] font-semibold">{name}</b>
                  <span className="block truncate text-[11.5px] text-faint">{role}</span>
                  <span className="mt-0.5 block truncate font-mono text-[11px] text-muted" title={container?.image}>
                    {container ? container.image.split('/').at(-1) : 'No container on this host'}
                  </span>
                </div>
                <Pill tone={status.tone}>{status.label}</Pill>
              </li>
            )
          })}
        </ul>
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
      <div className="grid items-start gap-4 xl:grid-cols-2">
        <div className="min-w-0 xl:col-span-2">
          <PlatformStackCard />
        </div>
        <RepositoryCard />
        <StacksSummary />
      </div>
    </>
  )
}
