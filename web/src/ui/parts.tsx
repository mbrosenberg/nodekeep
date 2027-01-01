import { Code, ConnectError } from '@connectrpc/connect'
import { Link, type LinkProps } from '@tanstack/react-router'
import { Fragment, type ReactNode, type RefCallback, use, useState } from 'react'
import { createPortal } from 'react-dom'
import { messageOf } from '../api'
import { Above } from './above'
import { type About, useRunAbout } from '../runs'
import { Button, LostDoings, Slot } from './action'
import { LiveLine } from './live'
import { LiveContext } from './live-context'
import { number } from './format'
import { Icon } from './icons'
import { Mark, type MarkKind } from './mark'
import { More } from './more'
import { PhoneLine } from './phone-line'
import { RowContext } from './row-context'
import { entries, type EntryName, type Tab, tabsOf } from './sections'

/** A page or a folder that another one is in. */
export interface Step {
  title: string
  link: LinkProps
}

/** Where something is, with a link to each step on the way. */
export function Path({ steps, children }: { steps: Step[]; children: ReactNode }) {
  return (
    <nav aria-label="Path" className="type-small -mt-1.5 -mb-4 flex flex-wrap items-center gap-x-2">
      {steps.map((step, index) => (
        <span key={index} className="text-bone-3 flex items-center gap-2">
          <Link {...step.link} className="hover:text-bone-1 py-1.5 break-all">
            {step.title}
          </Link>
          <Icon name="chevron" size={12} />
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
  /** The part of it that is open, if it has several. */
  tab?: string
  /** What the page is for or how it is there, in a sentence or two. */
  text?: ReactNode
  /** What the path calls the page, if that is not the title. */
  name?: string
  /** The pages above this one. */
  path?: Step[]
  status?: ReactNode
  /** What the page shows. Its header says what a run does with that. */
  about?: About
  actions?: ReactNode
  /** Less important ones, which a phone shows behind one button. */
  more?: ReactNode
  children: ReactNode
}

export function Page({ title, tab, text, name, path, status, about, actions, more, children }: PageProps) {
  const run = useRunAbout(about)
  const line = use(PhoneLine)
  const above = path?.at(-1)
  return (
    <>
      <title>{[tab, title, 'Nodekeep'].filter(Boolean).join(' · ')}</title>
      {line && above && createPortal(<Above step={above} />, line)}
      {path && (
        <div className="contents max-md:hidden">
          <Path steps={path}>{name ?? title}</Path>
        </div>
      )}
      <header className="flex flex-wrap items-start gap-x-6 gap-y-3">
        <div className="min-w-0 flex-1 basis-60">
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
            <h1 className="type-title text-balance">{title}</h1>
            {run ? <LiveLine run={run} /> : status}
          </div>
          {text && <p className="type-sentence text-bone-2 mt-1">{text}</p>}
        </div>
        <LiveContext value={run !== undefined}>
          <Slot beside about={about} className={`flex flex-wrap items-center gap-2 empty:hidden ${more ? 'relative max-md:w-full' : ''}`}>
            <LostDoings />
            {actions}
            {more && <More label={`More for ${title}`}>{more}</More>}
          </Slot>
        </LiveContext>
      </header>
      {children}
    </>
  )
}

interface EntryPageProps extends Omit<PageProps, 'title' | 'tab' | 'path' | 'name'> {
  entry: EntryName
  tab: string
  /** What it is called, if that is not the name of the entry. */
  title?: string
  counts?: Record<string, number | undefined>
  /** What the links to the other parts keep of the address. */
  search?: object
}

/** A page of an entry of the menu that has several parts. */
export function EntryPage({ entry, title = entries[entry].title, counts, search, children, ...page }: EntryPageProps) {
  const tabs = tabsOf(entry).map((tab) => (search ? { ...tab, link: { ...tab.link, search } as LinkProps } : tab))
  return (
    <Page title={title} {...page}>
      <Tabs label={entries[entry].title} tabs={tabs} current={page.tab} counts={counts} />
      {children}
    </Page>
  )
}

/** Shows the part that is open, where a phone has no space for all of them. */
const reveal: RefCallback<HTMLElement> = (list) => {
  const open = list?.querySelector<HTMLElement>('[aria-current]')
  if (list && open) list.scrollLeft = open.offsetLeft - (list.clientWidth - open.offsetWidth) / 2
}

/**
 * The parts of a page that has several. current is the title of the open one, if that has more
 * addresses than its own. counts says how much there is in one, by its title.
 */
export function Tabs({ label, tabs, current, counts = {} }: { label: string; tabs: Tab[]; current?: string; counts?: Record<string, number | undefined> }) {
  return (
    <nav
      ref={reveal}
      aria-label={label}
      className="relative flex flex-none gap-x-6 overflow-x-auto md:-mt-1 shadow-[inset_0_-1px_0_var(--color-rule-2)] [scrollbar-width:none] max-md:-mx-4 max-md:mask-r-from-[calc(100%-24px)] max-md:px-4"
    >
      {tabs.map((tab) => (
        <Link
          key={tab.title}
          {...tab.link}
          activeOptions={{ exact: true, includeSearch: false }}
          aria-current={tab.title === current ? 'page' : undefined}
          className={`type-name hover:text-bone-1 border-b-2 pt-2.5 pb-2 whitespace-nowrap -outline-offset-2! ${tab.title === current ? 'border-bone-1 text-bone-1' : 'text-bone-2 border-transparent'}`}
          activeProps={{ className: 'border-bone-1! text-bone-1!' }}
        >
          {tab.title}
          {counts[tab.title] ? <span className="type-small text-bone-3 ml-1 font-normal"> {number(counts[tab.title] ?? 0)}</span> : null}
        </Link>
      ))}
    </nav>
  )
}

/** Two parts next to each other, of which the first is the wider one. */
export function Columns({ children, side }: { children: ReactNode; side: ReactNode }) {
  return (
    <div className="flex flex-wrap items-start gap-x-10 gap-y-10">
      <div className="flex min-w-0 flex-[7_1_460px] flex-col gap-10 max-md:basis-full">{children}</div>
      <div className="flex min-w-0 flex-[4_1_300px] flex-col gap-10 max-md:basis-full">{side}</div>
    </div>
  )
}

/** The lines of a file that differ. */
export function Difference({ lines }: { lines: string[] }) {
  return (
    <pre aria-label="Lines that differ" tabIndex={0} className="plate type-mono-small max-h-[60vh] overflow-auto py-2.5">
      {lines.map((line, index) => (
        <div key={index} className={`px-4 ${line.startsWith('+') ? 'text-bone-1' : line.startsWith('-') ? 'text-bone-3' : 'text-bone-3 pt-2 first:pt-0'}`}>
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

/** A link can lead to a section that comes only once its data is there. */
const arrive: RefCallback<HTMLElement> = (section) => {
  if (section?.id && window.location.hash === `#${section.id}`) section.scrollIntoView()
}

/** A title with a line below it, and what belongs to it. */
export function Section({ id, title, note, actions, children }: SectionProps) {
  return (
    <section ref={arrive} id={id} aria-label={title} className="flex min-w-0 scroll-mt-16 flex-col [main>&:not(:first-child)]:mt-4">
      <RowContext value>
        <div className="border-rule-2 flex min-h-9 flex-wrap items-center gap-x-3 gap-y-2 border-b pb-2">
          <h2 className="type-heading">{title}</h2>
          {note && <span className="text-bone-3">{note}</span>}
          {actions && (
            <Slot beside className="ml-auto flex flex-wrap items-center gap-2">
              {actions}
            </Slot>
          )}
        </div>
      </RowContext>
      {/* Rows begin right below the line, and anything else has some space. */}
      <div className="flex min-w-0 flex-col gap-4 pt-4 has-[>[data-rows]:first-child]:pt-0">{children}</div>
    </section>
  )
}

/** What something is, and the button for it. */
export function Item({ title, action, children }: { title: ReactNode; action?: ReactNode; children?: ReactNode }) {
  return (
    <div data-rows className="flex flex-wrap items-center gap-x-5 gap-y-3 py-3">
      <div className="min-w-0 flex-1 basis-60">
        <p>{title}</p>
        {children && <p className="second-line">{children}</p>}
      </div>
      <RowContext value>
        <Slot className="flex flex-wrap items-center gap-2 empty:hidden">{action}</Slot>
      </RowContext>
    </div>
  )
}

/** Things with a line between them. With a label, they are a list. */
export function Rows({ id, label, children }: { id?: string; label?: string; children: ReactNode }) {
  const List = label === undefined ? 'div' : 'ul'
  return (
    <RowContext value>
      <List id={id} aria-label={label} data-rows className="rows min-w-0">
        {children}
      </List>
    </RowContext>
  )
}

/** Names on the left, and what they mean on the right. */
export function Facts({ facts }: { facts: [string, ReactNode][] }) {
  return (
    <RowContext value>
      <dl data-rows className="rows">
        {facts.map(([name, value]) => (
          <div key={name} className="grid min-h-9 grid-cols-[minmax(120px,1fr)_2fr] items-baseline gap-3 py-2">
            <dt className="text-bone-3 break-words">{name}</dt>
            <dd className="min-w-0 break-words">{value}</dd>
          </div>
        ))}
      </dl>
    </RowContext>
  )
}

/** The states that need no attention. Their words are quieter. */
const calm: MarkKind[] = ['good', 'waits', 'off', 'done', 'none']

/** What the state of something is, as a sign and a word. */
export function Status({ mark, children }: { mark: MarkKind; children: ReactNode }) {
  return (
    <span className="inline-flex items-baseline gap-2 whitespace-nowrap">
      <Mark kind={mark} />
      <span className={`inline-block first-letter:uppercase ${calm.includes(mark) ? 'text-bone-2' : 'font-medium'}`}>{children}</span>
    </span>
  )
}

/** A sentence with the sign of what it says. It wraps, unlike a state. */
export function Line({ mark, turning, className = '', children }: { mark: MarkKind; turning?: boolean; className?: string; children: ReactNode }) {
  return (
    <span className={`flex items-baseline gap-2.5 ${className}`}>
      <Mark kind={mark} turning={turning} />
      <span className={`min-w-0 break-words ${calm.includes(mark) ? 'text-bone-2' : ''}`}>{children}</span>
    </span>
  )
}

/** How much of a limit is used, from 0 to 1. A mere share of something is never too much. A wide one takes the space that there is. */
export function Meter({ value, label, share, wide }: { value: number; label: string; share?: boolean; wide?: boolean }) {
  const percent = Math.round(Math.min(1, Math.max(0, value)) * 100)
  return (
    <div role="meter" aria-label={label} aria-valuenow={percent} aria-valuemin={0} aria-valuemax={100} className={`bg-ground-3 h-1.5 w-full overflow-hidden rounded-xs ${wide ? '' : 'max-w-24'}`}>
      <div className={`h-full ${percent >= 90 && !share ? 'bg-orange' : 'bg-ash'}`} style={{ width: `${percent}%` }} />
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
    <span className={`type-mono break-words ${className}`}>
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
    <RowContext value>
      <div data-rows className="@container overflow-x-auto max-md:-mx-4 md:-mx-3 md:px-3">
        <table aria-label={label} className="w-full max-md:block">
          <thead className="max-md:hidden">
            <tr className="type-small text-bone-3 border-rule-1 border-b text-left">
              {columns.map((column) => (
                <th key={column.title} scope="col" className={`py-2 pr-4 font-normal last:pr-0 xl:pr-6 ${column.wide === 'very' ? 'max-2xl:hidden @max-[1100px]:hidden' : ''}`}>
                  {column.title || <span className="sr-only">Actions</span>}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="rows max-md:block">
            {rows.slice(0, length).map((row) => (
              <tr key={rowKey(row)} className="group/row has-data-receipt:animate-changed max-md:flex max-md:flex-wrap max-md:items-center max-md:gap-x-4 max-md:gap-y-2 max-md:px-4 max-md:py-4 md:hover:bg-ground-2">
                {columns.map((column, index) => {
                  const Cell = index === 0 ? 'th' : 'td'
                  return (
                    <Cell
                      key={column.title}
                      scope={index === 0 ? 'row' : undefined}
                      data-buttons={column.title === '' || undefined}
                      className={`text-left font-normal max-md:empty:hidden md:pr-4 md:last:pr-0 xl:pr-6 xl:last:pr-0 ${column.title === '' ? 'max-md:has-[a,button]:ml-auto align-top md:py-2' : 'align-baseline md:py-3'} ${index === 0 ? `${first} md:group-hover/row:shadow-[-12px_0_0_var(--color-ground-2)]` : 'md:last:group-hover/row:shadow-[12px_0_0_var(--color-ground-2)]'} ${column.below ? 'max-md:order-last max-md:basis-full' : ''} ${column.wide === 'very' ? 'max-2xl:hidden @max-[1100px]:hidden' : column.wide ? 'max-md:hidden' : ''}`}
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
      {(rows.length > length || more) && <Button word="Show more" className="self-start" onClick={showMore} />}
    </RowContext>
  )
}

export function Empty({ children }: { children: ReactNode }) {
  return <p className="type-sentence text-bone-2 py-2">{children}</p>
}

interface NoteProps {
  title: string
  children?: ReactNode
  action?: ReactNode
  mark?: MarkKind
}

/** Something that the user has to know, with what to do about it. */
export function Note({ title, children, action, mark = 'wrong' }: NoteProps) {
  return (
    <div className="type-sentence flex flex-wrap items-start gap-x-5 gap-y-2">
      <div className="flex min-w-0 flex-1 basis-80 items-baseline gap-2">
        <Mark kind={mark} />
        <div className="min-w-0">
          <p className="font-medium">{title}</p>
          {children && <div className="text-bone-2">{children}</div>}
        </div>
      </div>
      {action && (
        <RowContext value>
          <Slot className="flex flex-wrap items-center gap-2 max-md:pl-4 md:-my-1">{action}</Slot>
        </RowContext>
      )}
    </div>
  )
}

export const Loading = () => (
  <p role="status" className="text-bone-3">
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
