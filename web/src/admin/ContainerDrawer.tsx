import { useMemo } from 'react'
import { restartContainer, type Container } from '../api/client'
import { Drawer } from '../components/Drawer'
import { LogView } from '../components/LogView'
import { Button, Dot, ErrorLine, Notice, Pill } from '../components/ui'
import type { StartRun } from '../lib/actions'
import { containerStatus } from '../lib/containers'
import { dayAndTime, mib, parseLog, timeOfDay } from '../lib/format'
import { useResource } from '../lib/useResource'
import { RunProgress } from './RunView'

const LOG_LINES = 100
const LOG_REFRESH_MS = 5_000

function Logs({ container }: { container: Container }) {
  const { data, error } = useResource(`/api/v1/admin/containers/${container.id}/logs?tail=${LOG_LINES}`, LOG_REFRESH_MS)
  // Many programs write ordinary messages to stderr, so it is not marked as an error.
  const entries = useMemo(
    () => (data?.lines ?? []).map((line, key) => ({ key, time: line.timestamp ? timeOfDay(line.timestamp) : undefined, ...parseLog(line.message) })),
    [data],
  )
  return (
    <>
      <LogView label={`Logs of ${container.name}`} entries={entries} height="h-80">
        {data ? data.lines.length === 0 && 'This container has not written any logs.' : !error && 'Loading logs…'}
      </LogView>
      {error && <ErrorLine>{error}</ErrorLine>}
    </>
  )
}

/** Logs and details of a container, and the progress of its restart. */
export function ContainerDrawer({ container, restart, onClose }: { container: Container; restart: StartRun; onClose: () => void }) {
  const status = containerStatus(container)
  return (
    <Drawer
      title={container.name}
      subtitle={container.image}
      status={<Pill tone={status.tone}>{status.label}</Pill>}
      onClose={onClose}
      footer={
        <>
          <p className="min-w-0 flex-1 text-[12px] text-faint">Users may notice a short interruption.</p>
          <Button icon="restart" disabled={restart.busy} onClick={() => void restart.start(() => restartContainer(container.id))}>
            {restart.busy ? 'Restarting…' : 'Restart container'}
          </Button>
        </>
      }
    >
      {restart.failure && <Notice tone="fail">{restart.failure}</Notice>}
      {restart.runId && (
        <div className="mb-4">
          <RunProgress id={restart.runId} />
        </div>
      )}
      <div className="mb-2 flex items-center gap-2">
        <h3 className="section-label">Logs</h3>
        <span className="inline-flex items-center gap-1.5 text-[11.5px] text-muted">
          <Dot tone="ok" /> every {LOG_REFRESH_MS / 1_000} s
        </span>
      </div>
      <Logs key={container.id} container={container} />
      <h3 className="section-label mt-4 mb-2">Details</h3>
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3.5 gap-y-[7px] text-[13px] [&>dd]:truncate [&>dd]:text-right [&>dt]:text-faint">
        <dt>Status</dt>
        <dd title={container.status}>{container.status}</dd>
        <dt>Stack</dt>
        <dd>{container.stack || '–'}</dd>
        <dt>Service</dt>
        <dd>{container.service || '–'}</dd>
        <dt>CPU</dt>
        <dd>{container.cpu_percent === null ? '–' : `${container.cpu_percent.toFixed(1)}%`}</dd>
        <dt>Memory</dt>
        <dd>
          {container.memory_bytes === null ? '–' : `${mib(container.memory_bytes)} MiB`}
          {container.memory_bytes !== null && (container.memory_limit_bytes === null ? ' · no limit' : ` of ${mib(container.memory_limit_bytes)} MiB`)}
        </dd>
        <dt>Container ID</dt>
        <dd className="font-mono text-xs" title={container.id}>
          {container.id.slice(0, 12)}
        </dd>
        <dt>Created</dt>
        <dd>{dayAndTime(container.created_at)}</dd>
      </dl>
      {container.state === 'running' && container.memory_bytes === null && (
        <p className="mt-3 text-[12px] text-faint">Docker reports no memory use. If this persists, the kernel parameter cgroup_enable=memory may be missing.</p>
      )}
    </Drawer>
  )
}
