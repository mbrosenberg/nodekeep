import { useState } from 'react'
import { Bar, Card, Dot, Empty, Notice, Pill } from '../components/ui'
import { useAccount } from '../lib/account'
import { groupStacks, type Stack } from '../lib/containers'
import { mib, percent } from '../lib/format'
import { useLive } from '../lib/live'
import type { Tone } from '../lib/tones'
import { PageHeader } from './PageHeader'
import { StackIcon } from './StackIcon'
import { StackPanel } from './StackPanel'

interface StatusFilter {
  label: string
  /** Undefined matches every status. */
  tones?: Tone[]
  dot?: Tone
}

const all: StatusFilter = { label: 'All' }
const filters: StatusFilter[] = [
  all,
  { label: 'Running', tones: ['ok', 'info'], dot: 'ok' },
  { label: 'Failed', tones: ['fail', 'warn'], dot: 'fail' },
  { label: 'Stopped', tones: ['muted'], dot: 'muted' },
]

function Memory({ used, limit, label }: { used: number | null; limit: number | null; label: string }) {
  if (used === null) return <span className="text-faint">–</span>
  const share = percent(used, limit ?? 0)
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <span className="font-mono text-xs whitespace-nowrap">
        {mib(used)}
        {limit === null ? ' MiB' : ` / ${mib(limit)} MiB`}
      </span>
      {limit === null ? (
        <span className="text-[11px] text-faint">No limit</span>
      ) : (
        <Bar percent={share} label={`Memory of ${label}`} />
      )}
    </div>
  )
}

const healthLabels = { none: 'No check', starting: 'Starting', healthy: 'Healthy', unhealthy: 'Unhealthy', unknown: 'Unknown' }

function health({ containers }: Stack): string {
  const order = ['unhealthy', 'starting', 'unknown', 'healthy', 'none'] as const
  return healthLabels[order.find((value) => containers.some((container) => container.health === value)) ?? 'unknown']
}

function images({ containers }: Stack): string[] {
  return [...new Set(containers.map((container) => container.image))]
}

function matches(stack: Stack, query: string): boolean {
  return [stack.name, stack.id, ...stack.containers.flatMap(({ name, image }) => [name, image])].some((text) =>
    text.toLowerCase().includes(query),
  )
}

// On small screens, each row turns into a card with labeled values.
const cell = 'min-w-0 lg:table-cell lg:border-b lg:border-line lg:px-3 lg:py-2.5 lg:align-middle lg:group-last:border-b-0'

function CellLabel({ children }: { children: string }) {
  return <span className="mb-1 block text-[10px] font-semibold tracking-[0.08em] text-faint uppercase lg:hidden">{children}</span>
}

function StackRow({ stack, selected, onSelect }: { stack: Stack; selected: boolean; onSelect: () => void }) {
  const [image, ...others] = images(stack)
  return (
    <tr
      className={`group relative grid grid-cols-2 gap-x-3.5 gap-y-2.5 rounded-xl border p-3.5 lg:table-row lg:rounded-none lg:border-0 lg:p-0 ${
        selected ? 'border-mint/45 bg-surface-2 lg:bg-emerald/6' : 'border-line bg-surface-2 lg:bg-transparent lg:hover:bg-raised/60'
      }`}
    >
      <td className={`${cell} col-span-2 lg:pl-4 ${selected ? 'lg:shadow-[inset_2px_0_0_var(--color-emerald)]' : ''}`}>
        <div className="flex min-w-0 items-center gap-[11px]">
          <StackIcon stack={stack} />
          <div className="min-w-0">
            {/* The button covers the whole row. */}
            <button type="button" aria-pressed={selected} onClick={onSelect} className="block text-left font-semibold after:absolute after:inset-0">
              {stack.name}
            </button>
            <span className="block truncate font-mono text-[11.5px] text-faint" title={stack.host}>{stack.host ?? stack.id}</span>
          </div>
        </div>
      </td>
      <td className={cell}>
        <CellLabel>Status</CellLabel>
        <Pill tone={stack.status.tone}>{stack.status.label}</Pill>
      </td>
      <td className={cell}>
        <CellLabel>Image</CellLabel>
        <span className="block truncate font-mono text-xs" title={image}>
          {image}
        </span>
        <span className="text-[11.5px] text-faint">
          {stack.containers.length === 1 ? '1 container' : `${stack.containers.length} containers`}
          {others.length > 0 && `, ${others.length + 1} images`}
        </span>
      </td>
      <td className={cell}>
        <CellLabel>Health</CellLabel>
        <span className="text-[13px] text-muted">{health(stack)}</span>
      </td>
      <td className={`${cell} lg:pr-4`}>
        <CellLabel>Memory</CellLabel>
        <Memory used={stack.memoryBytes} limit={stack.memoryLimitBytes} label={stack.name} />
      </td>
    </tr>
  )
}

const columns: [string, string][] = [
  ['App', 'w-[34%]'],
  ['Status', 'w-[15%]'],
  ['Image', 'w-[21%]'],
  ['Health', 'w-[12%]'],
  ['Memory', ''],
]

export function AppsPage({ query }: { query: string }) {
  const { launcher } = useAccount()
  const { containers, containersError } = useLive()
  const [filter, setFilter] = useState(all)
  const [selectedId, setSelectedId] = useState<string>()

  const tiles = launcher?.groups.find((group) => group.id === 'applications')?.tiles ?? []
  const stacks = groupStacks(containers?.containers ?? [], tiles)
  const applications = stacks.filter((stack) => stack.application)
  const platform = stacks.filter((stack) => !stack.application && matches(stack, query))
  const inFilter = (stack: Stack, { tones }: StatusFilter) => !tones || tones.includes(stack.status.tone)
  const shown = applications.filter((stack) => inFilter(stack, filter) && matches(stack, query))
  const selected = stacks.find((stack) => stack.id === selectedId)
  const toggle = (stack: Stack) => setSelectedId(stack.id === selectedId ? undefined : stack.id)

  return (
    <>
      <PageHeader title="Apps">Containers on this host, grouped by stack. Select one to see its details and logs.</PageHeader>
      {containersError && <Notice tone="fail">{containersError}</Notice>}
      {containers && !containers.docker_available && (
        <Notice tone="warn">The host agent cannot reach Docker, so the state of the containers is unknown.</Notice>
      )}
      {!containers && !containersError && <Empty>Loading containers…</Empty>}
      {containers?.docker_available && (
        <div className={`grid items-start gap-4 ${selected ? 'xl:grid-cols-[minmax(0,1fr)_396px]' : ''}`}>
          <div className="flex min-w-0 flex-col gap-4">
            <Card
              title="Applications"
              actions={filters.map((option) => (
                <button
                  key={option.label}
                  type="button"
                  aria-pressed={option === filter}
                  onClick={() => setFilter(option)}
                  className={`inline-flex h-[26px] items-center gap-1.5 rounded-lg border px-2.5 text-xs font-medium ${
                    option === filter ? 'border-line-strong bg-raised text-ink' : 'border-line text-muted hover:text-ink'
                  }`}
                >
                  {option.dot && <Dot tone={option.dot} />}
                  {option.label} {applications.filter((stack) => inFilter(stack, option)).length}
                </button>
              ))}
            >
              {shown.length === 0 ? (
                <Empty>{applications.length === 0 ? 'No launcher application runs on this host.' : 'Nothing matches the filter.'}</Empty>
              ) : (
                <table className="block w-full lg:table lg:table-fixed">
                  <thead className="hidden lg:table-header-group">
                    <tr>
                      {columns.map(([title, width]) => (
                        <th key={title} scope="col" className={`section-label border-b border-line px-3 py-2.5 text-left first:pl-4 ${width}`}>
                          {title}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody className="grid gap-2.5 p-3 lg:table-row-group">
                    {shown.map((stack) => (
                      <StackRow key={stack.id} stack={stack} selected={stack === selected} onSelect={() => toggle(stack)} />
                    ))}
                  </tbody>
                </table>
              )}
            </Card>

            <Card title="Platform" note="Everything that is not on the launcher">
              {platform.length === 0 ? (
                <Empty>{query ? 'Nothing matches the filter.' : 'No other containers run on this host.'}</Empty>
              ) : (
                <ul className="grid grid-cols-2 gap-px overflow-hidden rounded-b-[14px] bg-line sm:grid-cols-3 lg:grid-cols-[repeat(auto-fill,minmax(140px,1fr))]">
                  {platform.map((stack) => (
                    <li key={stack.id} className="min-w-0 bg-surface">
                      <button
                        type="button"
                        aria-pressed={stack === selected}
                        onClick={() => toggle(stack)}
                        className={`block size-full px-3.5 py-3 text-left hover:bg-raised ${stack === selected ? 'bg-emerald/6' : ''}`}
                      >
                        <b className="flex items-center gap-2 text-[13px] font-semibold">
                          <Dot tone={stack.status.tone} />
                          <span className="truncate">{stack.name}</span>
                          <span className="sr-only">({stack.status.label})</span>
                        </b>
                        <span className="mt-0.5 block truncate font-mono text-[11.5px] text-faint">
                          {stack.memoryBytes === null ? stack.status.label : `${mib(stack.memoryBytes)} MiB`}
                        </span>
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </Card>
          </div>
          {selected && <StackPanel key={selected.id} stack={selected} onClose={() => setSelectedId(undefined)} />}
        </div>
      )}
    </>
  )
}
