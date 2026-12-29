import { useState } from 'react'
import { restartContainer, type Container } from '../api/client'
import { Icon } from '../components/Icon'
import { Cell, Row, Table, type Column } from '../components/Table'
import { Bar, Button, Card, Empty, FilterButtons, Pill } from '../components/ui'
import { useAccount } from '../lib/account'
import { useStartRun } from '../lib/actions'
import { applicationOf, containerStatus } from '../lib/containers'
import { matches } from '../lib/filter'
import { mib, percent } from '../lib/format'
import type { Tone } from '../lib/tones'
import { ContainerDrawer } from './ContainerDrawer'

const filters: { value: string; label: string; tone?: Tone; tones?: Tone[] }[] = [
  { value: 'all', label: 'All' },
  { value: 'running', label: 'Running', tone: 'ok', tones: ['ok', 'info'] },
  { value: 'failed', label: 'Failed', tone: 'fail', tones: ['fail', 'warn'] },
  { value: 'stopped', label: 'Stopped', tone: 'muted', tones: ['muted'] },
]

function inFilter(container: Container, value: string): boolean {
  const tones = filters.find((filter) => filter.value === value)?.tones
  return !tones || tones.includes(containerStatus(container).tone)
}

function Memory({ container: { name, memory_bytes: used, memory_limit_bytes: limit } }: { container: Container }) {
  if (used === null) return <span className="text-faint">–</span>
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <span className="font-mono text-xs whitespace-nowrap">
        {mib(used)}
        {limit === null ? ' MiB' : ` / ${mib(limit)} MiB`}
      </span>
      {limit === null ? <span className="text-[11px] text-faint">No limit</span> : <Bar percent={percent(used, limit)} label={`Memory of ${name}`} />}
    </div>
  )
}

const columns: Column[] = [
  { title: 'Container', width: 'w-[33%]' },
  { title: 'Stack', width: 'w-[15%]' },
  { title: 'Status', width: 'w-[15%]' },
  { title: 'Memory', width: 'w-[16%]' },
  { title: 'Actions', right: true },
]

/** All containers on the host, whether they belong to the repository or not. */
export function ContainersCard({ containers, query }: { containers: Container[]; query: string }) {
  const { launcher } = useAccount()
  const [filter, setFilter] = useState('all')
  const [opened, setOpened] = useState<{ id: string; name: string }>()
  const restart = useStartRun()

  const shown = containers
    .filter((container) => inFilter(container, filter) && matches(query, [container.name, container.image, container.stack]))
    .sort((a, b) => a.group.localeCompare(b.group) || a.name.localeCompare(b.name))
  // Applying a stack can replace the container by one with the same name.
  const selected = opened && (containers.find(({ id }) => id === opened.id) ?? containers.find(({ name }) => name === opened.name))
  const open = ({ id, name }: Container) => {
    restart.reset()
    setOpened({ id, name })
  }
  const running = containers.filter(({ state }) => state === 'running')
  const memoryUnknown = running.length > 0 && running.every((container) => container.memory_bytes === null)
  return (
    <Card
      title="Containers"
      actions={
        <FilterButtons
          options={filters.map((option) => ({ ...option, count: containers.filter((container) => inFilter(container, option.value)).length }))}
          value={filter}
          onChange={setFilter}
        />
      }
    >
      {memoryUnknown && (
        <p className="flex items-center gap-2 border-b border-line px-4 py-2.5 text-[12px] text-faint">
          <Icon name="memory" className="size-3.5 shrink-0" />
          Docker reports no memory use. If this persists, the kernel parameter cgroup_enable=memory may be missing.
        </p>
      )}
      {shown.length === 0 ? (
        <Empty>{containers.length === 0 ? 'No containers exist on this host.' : 'Nothing matches the filter.'}</Empty>
      ) : (
        <Table label="Containers" columns={columns}>
          {shown.map((container) => {
            const status = containerStatus(container)
            return (
              <Row key={container.id}>
                <Cell label="Container" place="title">
                  <b className="block truncate font-mono text-[12.5px] font-semibold" title={container.name}>
                    {container.name}
                  </b>
                  <span className="block truncate font-mono text-[11.5px] text-faint" title={container.image}>
                    {container.image}
                  </span>
                </Cell>
                <Cell label="Stack">
                  <span className="block truncate text-[13px] text-muted">
                    {applicationOf(container.stack, launcher)?.name ?? (container.stack || '–')}
                  </span>
                </Cell>
                <Cell label="Status" place="status">
                  <span title={container.status}>
                    <Pill tone={status.tone}>{status.label}</Pill>
                  </span>
                </Cell>
                <Cell label="Memory">
                  <Memory container={container} />
                </Cell>
                <Cell place="wide">
                  <div className="flex gap-2 lg:justify-end">
                    <Button icon="logs" aria-label={`Logs of ${container.name}`} onClick={() => open(container)}>
                      Logs
                    </Button>
                    <Button
                      icon="restart"
                      aria-label={`Restart ${container.name}`}
                      disabled={restart.busy}
                      onClick={() => {
                        open(container)
                        void restart.start(() => restartContainer(container.id))
                      }}
                    >
                      Restart
                    </Button>
                  </div>
                </Cell>
              </Row>
            )
          })}
        </Table>
      )}
      {selected && <ContainerDrawer container={selected} restart={restart} onClose={() => setOpened(undefined)} />}
    </Card>
  )
}
