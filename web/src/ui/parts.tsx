import { Code, ConnectError } from '@connectrpc/connect'
import { Link, type LinkProps } from '@tanstack/react-router'
import { Fragment, type ReactNode, useState } from 'react'
import { messageOf } from '../api'
import { Button } from './action'
import { number } from './format'
import { Icon } from './icons'
import { More } from './more'
import type { Tab } from './sections'
import { type Tone, toneTexts } from './tone'

/** A page or a folder that another one is in. */
export interface Step {
  title: string
  link: LinkProps
}

/** Where something is, with a link to each step on the way. */
export function Path({ steps, children }: { steps: Step[]; children: ReactNode }) {
  return (
    <nav aria-label="Path" className="flex flex-wrap items-center gap-x-2">
      {steps.map((step, index) => (
        <span key={index} className="text-muted flex items-center gap-2">
          <Link {...step.link} className="hover:text-ink py-1.5 break-all">
            {step.title}
          </Link>
          <Icon name="arrow" size={14} />
        </span>
      ))}
      <span aria-current="page" className="py-1.5 break-all">
        {children}
      </span>
    </nav>
  )
}

export interface PageProps {
  title: string
  /** What the page is for, in one sentence. */
  text?: string
  /** What the path calls the page, if that is not the title. */
  name?: string
  /** The pages above this one. */
  path?: Step[]
  status?: ReactNode
  actions?: ReactNode
  /** Less important ones, which a phone shows behind one button. */
  more?: ReactNode
  children: ReactNode
}

export function Page({ title, text, name, path, status, actions, more, children }: PageProps) {
  return (
    <>
      <title>{`${title} · Nodekeep`}</title>
      {path && <Path steps={path}>{name ?? title}</Path>}
      <header className="flex flex-wrap items-center gap-x-6 gap-y-3">
        <div className="min-w-0 flex-1 basis-60">
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
            <h1 className="text-[26px] leading-tight tracking-tight text-balance">{title}</h1>
            {status}
          </div>
          {text && <p className="text-muted font-sans">{text}</p>}
        </div>
        {actions && (
          <div className={`flex flex-wrap items-center gap-3 max-md:gap-2 ${more ? 'relative max-md:w-full' : ''}`}>
            {actions}
            {more && <More label={`More for ${title}`}>{more}</More>}
          </div>
        )}
      </header>
      {children}
    </>
  )
}

/**
 * The parts of a page that has several. counts says how much there is in one, by its title.
 * They take a second line where one is too short, so that all of them can be seen.
 */
export function Tabs({ label, tabs, counts = {} }: { label: string; tabs: Tab[]; counts?: Record<string, number | undefined> }) {
  return (
    <nav aria-label={label} className="border-line -mt-1 flex flex-wrap gap-x-6 border-b max-md:gap-x-5">
      {tabs.map((tab) => (
        <Link
          key={tab.title}
          {...tab.link}
          activeOptions={{ exact: true, includeSearch: false }}
          className="text-muted hover:text-ink -mb-px border-b-2 border-transparent py-2 whitespace-nowrap max-md:py-3"
          activeProps={{ className: 'border-primary! text-ink! font-semibold' }}
        >
          {counts[tab.title] ? `${tab.title} (${number(counts[tab.title] ?? 0)})` : tab.title}
        </Link>
      ))}
    </nav>
  )
}

/** Two parts next to each other, of which the first is the wider one. */
export function Columns({ children, side }: { children: ReactNode; side: ReactNode }) {
  return (
    <div className="flex flex-wrap items-start gap-x-8 gap-y-6">
      <div className="flex min-w-0 flex-[7_1_460px] flex-col gap-6 max-md:basis-full">{children}</div>
      <div className="flex min-w-0 flex-[4_1_300px] flex-col gap-6 max-md:basis-full">{side}</div>
    </div>
  )
}

/** The lines of a file that differ. */
export function Difference({ lines }: { lines: string[] }) {
  return (
    <pre aria-label="Lines that differ" tabIndex={0} className="border-line bg-log max-h-[60vh] overflow-auto rounded-[10px] border py-2.5 font-mono text-[12.5px]">
      {lines.map((line, index) => (
        <div key={index} className={`px-4 ${line.startsWith('+') ? 'text-good' : line.startsWith('-') ? 'text-critical' : 'text-muted pt-2 first:pt-0'}`}>
          {line}
        </div>
      ))}
    </pre>
  )
}

interface SectionProps {
  /** For links that lead to it. */
  id?: string
  title: string
  note?: ReactNode
  actions?: ReactNode
  children: ReactNode
}

export function Section({ id, title, note, actions, children }: SectionProps) {
  return (
    <section id={id} aria-label={title} className="flex min-w-0 flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <h2 className="text-sm">{title}</h2>
        {note && <span className="text-muted">{note}</span>}
        {actions && <div className="ml-auto flex gap-3">{actions}</div>}
      </div>
      {children}
    </section>
  )
}

/** What something is, and the button for it. */
export function Item({ title, action, children }: { title: ReactNode; action?: ReactNode; children?: ReactNode }) {
  return (
    <div className="card flex flex-wrap items-center gap-x-5 gap-y-3 px-4 py-3">
      <div className="min-w-0 flex-1 basis-60">
        <p>{title}</p>
        {children && <p className="text-muted font-sans">{children}</p>}
      </div>
      {action}
    </div>
  )
}

/** Lines of a card, separated from each other. */
export function Lines({ children }: { children: ReactNode }) {
  return <div className="card [&>*+*]:border-line [&>*+*]:border-t">{children}</div>
}

/** Names on the left, and what they mean on the right. */
export function Facts({ facts }: { facts: [string, ReactNode][] }) {
  return (
    <dl className="card [&>*+*]:border-line [&>*+*]:border-t">
      {facts.map(([name, value]) => (
        <div key={name} className="grid grid-cols-[minmax(120px,1fr)_2fr] items-center gap-3 px-4 py-2.5">
          <dt className="text-muted break-words">{name}</dt>
          <dd className="min-w-0 font-sans break-words">{value}</dd>
        </div>
      ))}
    </dl>
  )
}

const dots: Record<Tone, string> = {
  good: 'bg-good', running: 'bg-running', critical: 'bg-critical', high: 'bg-high', medium: 'bg-medium', muted: 'bg-muted',
}

export function Status({ tone, children }: { tone: Tone; children: ReactNode }) {
  return (
    <span className={`inline-flex items-center gap-2 whitespace-nowrap ${toneTexts[tone]}`}>
      <span aria-hidden="true" className={`size-2 rounded-full ${dots[tone]}`} />
      {children}
    </span>
  )
}

/** How much of a limit is used, from 0 to 1. A mere share of something is never too much. A wide one takes the space that there is. */
export function Meter({ value, label, share, wide }: { value: number; label: string; share?: boolean; wide?: boolean }) {
  const percent = Math.round(Math.min(1, Math.max(0, value)) * 100)
  return (
    <div role="meter" aria-label={label} aria-valuenow={percent} aria-valuemin={0} aria-valuemax={100} className={`bg-soft h-1 w-full rounded-sm ${wide ? '' : 'max-w-24'}`}>
      <div className={`h-1 rounded-sm ${percent >= 90 && !share ? 'bg-critical' : 'bg-primary'}`} style={{ width: `${percent}%` }} />
    </div>
  )
}

/**
 * An address, the name of an image, or a fingerprint. It does not break inside a word, but between
 * its parts: an address after a dot, an image after a slash, and a fingerprint after a colon. Only a
 * digest is so long that it breaks anywhere.
 */
export function LongName({ children, className = '' }: { children: string; className?: string }) {
  const parts = children.split(children.includes('/') ? /(?<=[/@])/ : children.includes('.') ? /(?<=\.)/ : /(?<=:)/)
  return (
    <span className={`break-words ${className}`}>
      {parts.map((part, index) => (
        <Fragment key={index}>
          {index > 0 && <wbr />}
          {part.length > 60 ? <span className="wrap-anywhere">{part}</span> : part}
        </Fragment>
      ))}
    </span>
  )
}

export interface Column<T> {
  title: string
  cell: (row: T) => ReactNode
  /** Leaves the column out on a phone, or on everything but a large screen. */
  wide?: boolean | 'very'
  /** Gives it a line of its own on a phone, below the buttons. */
  below?: boolean
}

interface TableProps<T> {
  label: string
  columns: Column<T>[]
  rows: T[]
  rowKey: (row: T) => string
  /** What to say if there are no rows. */
  empty: ReactNode
  /** Loads more rows, if there are any. */
  more?: () => void
}

/** How many rows a table shows at first. */
const pageLength = 100

/** A table that turns into a list on a phone. The column with the buttons has no title. */
export function Table<T>({ label, columns, rows, rowKey, empty, more }: TableProps<T>) {
  const [length, setLength] = useState(pageLength)
  const showMore = () => {
    setLength(length + pageLength)
    if (length + pageLength > rows.length) more?.()
  }
  if (rows.length === 0) return <Empty>{empty}</Empty>
  // On a phone, a row with buttons gets a second line for them and for what is not its name.
  const first = `max-md:min-w-0 max-md:flex-1 max-md:basis-40 ${columns.filter((column) => !column.wide && !column.below).length > 2 ? 'max-md:group-has-[[data-buttons]_:is(a,button)]/row:basis-full' : ''}`
  return (
    <>
      <div className="card overflow-x-auto!">
        <table aria-label={label} className="w-full max-md:block">
          <thead className="max-md:hidden">
            <tr className="bg-raised text-muted text-left text-xs">
              {columns.map((column) => (
                <th key={column.title} scope="col" className={`px-3.5 py-2 font-medium ${column.wide === 'very' ? 'max-2xl:hidden' : ''}`}>
                  {column.title || <span className="sr-only">Actions</span>}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="max-md:block">
            {rows.slice(0, length).map((row) => (
              <tr key={rowKey(row)} className="group/row border-line max-md:flex max-md:flex-wrap max-md:items-center max-md:gap-x-4 max-md:gap-y-1 max-md:border-b max-md:px-4 max-md:py-3 max-md:last:border-b-0 md:border-t">
                {columns.map((column, index) => {
                  const Cell = index === 0 ? 'th' : 'td'
                  return (
                    <Cell
                      key={column.title}
                      scope={index === 0 ? 'row' : undefined}
                      data-buttons={column.title === '' || undefined}
                      className={`text-left align-middle font-normal md:px-3.5 md:py-2 ${index === 0 ? first : ''} ${column.title === '' ? 'max-md:empty:hidden max-md:has-[a,button]:ml-auto' : ''} ${column.below ? 'max-md:order-last max-md:basis-full max-md:empty:hidden' : ''} ${column.wide === 'very' ? 'max-2xl:hidden' : column.wide ? 'max-md:hidden' : ''}`}
                    >
                      {column.cell(row)}
                    </Cell>
                  )
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {(rows.length > length || more) && <Button word="Show more" className="self-center" onClick={showMore} />}
    </>
  )
}

export function Empty({ children }: { children: ReactNode }) {
  return <p className="card text-muted px-4 py-6 font-sans">{children}</p>
}

const notes = { critical: 'border-critical bg-critical-bg', high: 'border-high bg-high-bg', calm: 'border-line bg-surface', good: 'border-primary bg-raised' }

/** Something that the user has to know, with what to do about it. */
export function Note({ title, children, action, tone = 'critical' }: { title: string; children?: ReactNode; action?: ReactNode; tone?: keyof typeof notes }) {
  return (
    <div className={`${notes[tone]} flex flex-wrap items-center gap-x-5 gap-y-3 rounded-[10px] border px-4 py-3.5 font-sans`}>
      <div className="min-w-0 flex-1 basis-80">
        <p className="text-sm font-semibold">{title}</p>
        {children && <div className="text-muted">{children}</div>}
      </div>
      {action && <div className="flex flex-wrap gap-3">{action}</div>}
    </div>
  )
}

export const Loading = () => (
  <p role="status" className="text-muted">
    Loading
  </p>
)

interface Loaded<T> {
  data: T | undefined
  error: unknown
  refetch: () => unknown
}

/** Shows data once it is there, and what is wrong if it cannot be loaded. */
export function Load<T>({ from, children }: { from: Loaded<T>; children: (data: T) => ReactNode }) {
  // What is gone must not look as if it was still there.
  const gone = from.error && ConnectError.from(from.error).code === Code.NotFound
  if (from.data !== undefined && !gone) return children(from.data)
  if (from.error) {
    return (
      <Note title="This cannot be loaded" action={<Button word="Try again" onClick={() => from.refetch()} />}>
        {messageOf(from.error)}
      </Note>
    )
  }
  return <Loading />
}
