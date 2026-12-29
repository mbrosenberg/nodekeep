import { useEffect, useRef, useState } from 'react'
import type { Container, LogLine } from '../api/client'
import { Icon } from '../components/Icon'
import { Bar, Dot, Pill } from '../components/ui'
import { containerStatus, type Stack } from '../lib/containers'
import { dayAndTime, mib, parseLog, percent, timeOfDay } from '../lib/format'
import { useResource } from '../lib/useResource'
import { StackIcon } from './StackIcon'

const LOG_LINES = 100
const LOG_REFRESH_MS = 5_000

function ContainerRow({ container }: { container: Container }) {
  const status = containerStatus(container)
  const { memory_bytes: used, memory_limit_bytes: limit, cpu_percent: cpu } = container
  const share = percent(used ?? 0, limit ?? 0)
  return (
    <li className="grid grid-cols-[minmax(0,1fr)_auto_92px] items-center gap-3 border-b border-line py-2.5 last:border-b-0">
      <div className="min-w-0">
        <b className="block truncate font-mono text-[12.5px] font-semibold" title={container.name}>
          {container.name}
        </b>
        <span className="block truncate text-[11.5px] text-faint" title={container.status}>
          {cpu !== null && `${cpu.toFixed(1)}% CPU · `}
          {container.status}
        </span>
      </div>
      <Pill tone={status.tone}>{status.label}</Pill>
      <div className="flex flex-col gap-1.5 font-mono text-xs whitespace-nowrap">
        {used === null ? '–' : limit === null ? `${mib(used)} MiB` : `${mib(used)} / ${mib(limit)}`}
        {used !== null && limit !== null && <Bar percent={share} label={`Memory of ${container.name}`} />}
      </div>
    </li>
  )
}

const levelColors = { debug: 'text-faint', info: 'text-teal-300', warn: 'text-amber', error: 'text-rose' }

function LogRow({ line }: { line: LogLine }) {
  const { level, text } = parseLog(line.message)
  return (
    <div>
      {line.timestamp && <span className="text-faint">{timeOfDay(line.timestamp)} </span>}
      {level && <span className={levelColors[level]}>{level.toUpperCase().padEnd(6)}</span>}
      {/* Many programs write ordinary messages to stderr, so it is not marked as an error. */}
      <span>{text}</span>
    </div>
  )
}

function Logs({ container }: { container: Container }) {
  const { data, error } = useResource(`/api/v1/admin/containers/${container.id}/logs?tail=${LOG_LINES}`, LOG_REFRESH_MS)
  const view = useRef<HTMLDivElement>(null)
  // Follow the end of the log, unless the user scrolled up to read.
  const following = useRef(true)
  const lines = data?.lines

  useEffect(() => {
    if (view.current && following.current) view.current.scrollTop = view.current.scrollHeight
  }, [lines])

  return (
    <>
      <div
        ref={view}
        role="log"
        aria-label={`Logs of ${container.name}`}
        tabIndex={0}
        onScroll={({ currentTarget: { scrollTop, scrollHeight, clientHeight } }) => {
          following.current = scrollHeight - scrollTop - clientHeight < 24
        }}
        className="h-72 overflow-y-auto rounded-[10px] border border-line bg-canvas px-3 py-2.5 font-mono text-[11.5px] leading-[1.7] [overflow-wrap:anywhere] whitespace-pre-wrap text-slate-300"
      >
        {lines?.map((line, index) => <LogRow key={index} line={line} />)}
        {lines?.length === 0 && <span className="text-faint">This container has not written any logs.</span>}
        {!lines && !error && <span className="text-faint">Loading logs…</span>}
      </div>
      {error && <p className="mt-2 text-xs text-rose">{error}</p>}
    </>
  )
}

export function StackPanel({ stack, onClose }: { stack: Stack; onClose: () => void }) {
  const [chosenId, setChosenId] = useState<string>()
  const closeButton = useRef<HTMLButtonElement>(null)
  // A recreated container has a new ID, so fall back to one that exists.
  const container = stack.containers.find(({ id }) => id === chosenId) ?? stack.containers[0]

  useEffect(() => {
    const previous = document.activeElement
    closeButton.current?.focus({ preventScroll: true })
    return () => {
      if (previous instanceof HTMLElement) previous.focus({ preventScroll: true })
    }
  }, [])
  useEffect(() => {
    const close = (event: KeyboardEvent) => event.key === 'Escape' && onClose()
    window.addEventListener('keydown', close)
    return () => window.removeEventListener('keydown', close)
  }, [onClose])

  if (!container) return null
  return (
    <aside
      aria-label={`Details of ${stack.name}`}
      className="fixed inset-0 z-40 flex flex-col overflow-y-auto bg-surface-2 lg:left-auto lg:w-[430px] lg:border-l lg:border-line-strong xl:sticky xl:inset-auto xl:top-[72px] xl:z-auto xl:max-h-[calc(100dvh-88px)] xl:w-auto xl:rounded-[14px] xl:border xl:border-line"
    >
      <header className="sticky top-0 z-10 flex items-center gap-2.5 border-b border-line-strong bg-surface-2 px-4 py-2.5">
        <StackIcon stack={stack} />
        <div className="min-w-0 flex-1">
          <h2 className="truncate text-[13.5px] font-semibold">{stack.name}</h2>
          <span className="block truncate font-mono text-[11.5px] text-faint">{stack.host ?? stack.id}</span>
        </div>
        <Pill tone={stack.status.tone}>{stack.status.label}</Pill>
        <button
          ref={closeButton}
          type="button"
          aria-label="Close"
          onClick={onClose}
          className="grid size-7 place-items-center rounded-lg border border-line text-faint hover:text-ink"
        >
          <Icon name="close" className="size-[15px]" />
        </button>
      </header>

      <div className="px-4 py-3.5">
        <h3 className="section-label">Containers</h3>
        <ul>
          {stack.containers.map((item) => (
            <ContainerRow key={item.id} container={item} />
          ))}
        </ul>

        <div className="mt-4 mb-2 flex h-6 items-center gap-2">
          <h3 className="section-label">Logs</h3>
          <span className="inline-flex items-center gap-1.5 text-[11.5px] text-muted">
            <Dot tone="ok" /> every {LOG_REFRESH_MS / 1_000} s
          </span>
          {stack.containers.length > 1 && (
            <select
              aria-label="Container"
              value={container.id}
              onChange={(event) => setChosenId(event.target.value)}
              className="ml-auto h-6 max-w-44 rounded-md border border-line-strong bg-surface px-1.5 font-mono text-[11px] text-muted"
            >
              {stack.containers.map(({ id, name }) => (
                <option key={id} value={id}>
                  {name}
                </option>
              ))}
            </select>
          )}
        </div>
        <Logs key={container.id} container={container} />

        <h3 className="section-label mt-4 mb-2">Details</h3>
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3.5 gap-y-[7px] text-[13px] [&>dd]:truncate [&>dd]:text-right [&>dt]:text-faint">
          <dt>Image</dt>
          <dd className="font-mono text-xs" title={container.image}>
            {container.image}
          </dd>
          <dt>Container ID</dt>
          <dd className="font-mono text-xs" title={container.id}>
            {container.id.slice(0, 12)}
          </dd>
          <dt>Service</dt>
          <dd>{container.service || '–'}</dd>
          <dt>Created</dt>
          <dd>{dayAndTime(container.created_at)}</dd>
        </dl>
      </div>
    </aside>
  )
}
