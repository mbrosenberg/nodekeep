import { useState } from 'react'
import type { Stack } from '../api/client'
import { Button, Card, Empty, ErrorLine, FilterButtons, Pill } from '../components/ui'
import { useAccount } from '../lib/account'
import { applicationOf } from '../lib/containers'
import { matches } from '../lib/filter'
import { runningContainers, stackStatus } from '../lib/git'
import { useSearchParam } from '../lib/router'
import { useStacks } from '../lib/useStacks'
import { AppIcon } from './AppIcon'
import { StackDrawer } from './StackDrawer'

const filters = [
  { value: 'all', label: 'All' },
  { value: 'in_sync', label: 'In sync', tone: 'ok' },
  { value: 'drifted', label: 'Drifted', tone: 'warn' },
  { value: 'missing', label: 'Missing', tone: 'info' },
  { value: 'failed', label: 'Failed', tone: 'fail' },
] as const

type Filter = (typeof filters)[number]['value']

function describe(stack: Stack): string {
  if (stack.message) return stack.message
  if (stack.drift === 'missing') return 'Not deployed'
  const running = runningContainers(stack)
  if (stack.change_count === 0) return running
  return `${stack.change_count === 1 ? '1 change' : `${stack.change_count} changes`} · ${running}`
}

/**
 * Stacks in the configuration repository, and how they relate to the host. The
 * address of the page names the stack whose review is open, so that others can
 * link to it.
 */
export function StacksCard({ query }: { query: string }) {
  const { launcher } = useAccount()
  const { data, error } = useStacks()
  const [filter, setFilter] = useState<Filter>('all')
  const [requested, setSelected] = useSearchParam('stack')

  const title = (stack: string) => applicationOf(stack, launcher)?.name ?? stack
  const inFilter = (stack: Stack, value: Filter) => value === 'all' || stack.drift === value
  const stacks = data?.stacks ?? []
  // Anybody can write a link. Only a name from the repository opens something.
  const selected = stacks.find((stack) => stack.name === requested)?.name
  const shown = stacks.filter((stack) => inFilter(stack, filter) && matches(query, [stack.name, title(stack.name), ...stack.images]))
  return (
    <Card
      title="Stacks"
      note="Git compared with live containers"
      actions={
        stacks.length > 0 && (
          <FilterButtons
            options={filters.map((option) => ({ ...option, count: stacks.filter((stack) => inFilter(stack, option.value)).length }))}
            value={filter}
            onChange={setFilter}
          />
        )
      }
    >
      {error && <ErrorLine>{error}</ErrorLine>}
      {!data && !error && <Empty>Comparing stacks…</Empty>}
      {data && requested !== undefined && selected === undefined && <ErrorLine>The repository contains no stack with the name “{requested}”.</ErrorLine>}
      {data && shown.length === 0 && <Empty>{stacks.length === 0 ? 'The repository contains no stacks.' : 'Nothing matches the filter.'}</Empty>}
      <ul>
        {shown.map((stack) => {
          const status = stackStatus(stack)
          const pending = stack.drift !== 'in_sync'
          return (
            <li
              key={stack.name}
              className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-2.5 border-b border-line px-4 py-2.5 last:border-b-0 md:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)_96px_128px]"
            >
              <div className="flex min-w-0 items-center gap-[11px]">
                <AppIcon tile={applicationOf(stack.name, launcher)} />
                <div className="min-w-0">
                  <b className="block truncate font-semibold">{title(stack.name)}</b>
                  <span className="block truncate text-[11.5px] text-faint" title={describe(stack)}>
                    {describe(stack)}
                  </span>
                </div>
              </div>
              <div className="hidden min-w-0 md:block">
                <span className="block truncate font-mono text-xs" title={stack.images.join(', ')}>
                  {stack.images[0]}
                </span>
                <span className="block truncate text-[11.5px] text-faint">
                  {stack.images.length > 1 ? `and ${stack.images.length - 1} more` : stack.path}
                </span>
              </div>
              <div>
                <Pill tone={status.tone}>{status.label}</Pill>
              </div>
              <div className="col-span-2 md:col-span-1 md:text-right">
                <Button
                  kind={stack.drift === 'drifted' || stack.drift === 'missing' ? 'primary' : 'secondary'}
                  aria-label={`${pending ? 'Review and apply' : 'Review'} ${title(stack.name)}`}
                  onClick={() => setSelected(stack.name)}
                >
                  {pending ? 'Review & Apply' : 'Review'}
                </Button>
              </div>
            </li>
          )
        })}
      </ul>
      {selected && <StackDrawer name={selected} title={title(selected)} onClose={() => setSelected(undefined)} />}
    </Card>
  )
}
