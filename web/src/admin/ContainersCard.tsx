import { useState } from 'react'
import { restartContainer, type Container } from '../api/client'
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

// On small screens, each row turns into a card with labeled values.
const cell = 'min-w-0 lg:table-cell lg:border-b lg:border-line lg:px-3 lg:py-2.5 lg:align-middle lg:group-last:border-b-0'

function CellLabel({ children }: { children: string }) {
  return <span className="mb-1 block text-[10px] font-semibold tracking-[0.08em] text-faint uppercase lg:hidden">{children}</span>
}

const columns: [string, string][] = [
  ['Container', 'w-[33%]'],
  ['Stack', 'w-[15%]'],
  ['Status', 'w-[15%]'],
  ['Memory', 'w-[16%]'],
  ['Actions', ''],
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
      {shown.length === 0 ? (
        <Empty>{containers.length === 0 ? 'No containers exist on this host.' : 'Nothing matches the filter.'}</Empty>
      ) : (
        <table className="block w-full lg:table lg:table-fixed">
          <thead className="hidden lg:table-header-group">
            <tr>
              {columns.map(([title, width]) => (
                <th key={title} scope="col" className={`section-label border-b border-line px-3 py-2.5 text-left first:pl-4 last:pr-4 last:text-right ${width}`}>
                  {title}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="grid gap-2.5 p-3 lg:table-row-group">
            {shown.map((container) => {
              const status = containerStatus(container)
              return (
                <tr
                  key={container.id}
                  className="group grid grid-cols-2 gap-x-3.5 gap-y-2.5 rounded-xl border border-line bg-surface-2 p-3.5 lg:table-row lg:rounded-none lg:border-0 lg:bg-transparent lg:p-0 lg:hover:bg-raised/60"
                >
                  <td className={`${cell} col-span-2 lg:pl-4`}>
                    <b className="block truncate font-mono text-[12.5px] font-semibold" title={container.name}>
                      {container.name}
                    </b>
                    <span className="block truncate font-mono text-[11.5px] text-faint" title={container.image}>
                      {container.image}
                    </span>
                  </td>
                  <td className={`${cell} col-span-2 lg:col-span-1`}>
                    <CellLabel>Stack</CellLabel>
                    <span className="block truncate text-[13px] text-muted">
                      {applicationOf(container.stack, launcher)?.name ?? (container.stack || '–')}
                    </span>
                  </td>
                  <td className={cell}>
                    <CellLabel>Status</CellLabel>
                    <span title={container.status}>
                      <Pill tone={status.tone}>{status.label}</Pill>
                    </span>
                  </td>
                  <td className={cell}>
                    <CellLabel>Memory</CellLabel>
                    <Memory container={container} />
                  </td>
                  <td className={`${cell} col-span-2 lg:pr-4`}>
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
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      )}
      {selected && <ContainerDrawer container={selected} restart={restart} onClose={() => setOpened(undefined)} />}
    </Card>
  )
}
