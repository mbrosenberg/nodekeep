import { Code, ConnectError } from '@connectrpc/connect'
import { Link, type LinkProps } from '@tanstack/react-router'
import { Fragment, type ReactNode, type RefCallback, use, useLayoutEffect, useRef } from 'react'
import { createPortal } from 'react-dom'
import { messageOf } from '../api'
import type { Tab } from '../areas/area'
import { useSession } from '../pages/use-session'
import { Above } from './above'
import { type About, useRunAbout } from '../runs'
import { pressArrow } from './arrows'
import { Button, LostDoings, Slot } from './action'
import { LiveLine } from './live'
import { LiveContext } from './live-context'
import { number } from './format'
import { Icon } from './icons'
import { Mark, type MarkKind, type Warning, WarningMark } from './mark'
import { More } from './more'
import { PhoneLine } from './phone-line'
import { RowContext } from './row-context'
import { entries, type EntryName, tabsOf } from './sections'
import { useMarks } from './use-marks'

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
          <Link {...step.link} className="target hover:text-bone-1 py-1.5 break-all">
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
  /** How it is, in a line of its own below the title. A run that changes it comes before that. */
  state?: ReactNode
  /** What somebody should know about it, in a line or two. */
  notices?: ReactNode
  /** What the page shows. Its header says what a run does with that. */
  about?: About
  actions?: ReactNode
  /** Less important ones, which a phone shows behind one button. */
  more?: ReactNode
  children: ReactNode
}

// On a phone, one button stands next to the title, and several have a line of their own below what the page says.
const below = 'max-md:order-1 max-md:mt-3 max-md:w-full'
const several = 'max-md:has-[>:nth-child(2)]:order-1 max-md:has-[>:nth-child(2)]:mt-3 max-md:has-[>:nth-child(2)]:w-full'

export function Page({ title, tab, text, name, path, status, state, notices, about, actions, more, children }: PageProps) {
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
      <header className="flex flex-wrap items-start gap-x-6 gap-y-3 max-md:items-center max-md:gap-y-0">
        <div className="min-w-0 flex-1 basis-60 max-md:contents">
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 max-md:flex-1 max-md:basis-40">
            <h1 className="type-title text-balance">{title}</h1>
            {state === undefined && (run ? <LiveLine run={run} /> : status)}
          </div>
          {state !== undefined && (
            <div className="type-sentence text-bone-2 mt-1 flex min-h-5 max-md:order-1 max-md:basis-full flex-wrap items-baseline gap-x-4 gap-y-0.5">
              {run && <LiveLine run={run} />}
              {state}
            </div>
          )}
          {notices && (
            <div data-notices className="mt-2.5 flex max-md:order-1 max-md:basis-full flex-col gap-2 empty:hidden">
              {notices}
            </div>
          )}
          {text && <p className="type-sentence text-bone-2 mt-1 max-md:order-1 max-md:basis-full">{text}</p>}
        </div>
        <LiveContext value={run !== undefined}>
          <Slot beside about={about} className={`flex flex-wrap items-center gap-2 empty:hidden ${more ? `relative ${below}` : several}`}>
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
  /** What matters most about it, above its parts. */
  facts?: ReactNode
  counts?: Record<string, number | undefined>
  /** What the links to the other parts keep of the address. */
  search?: object
}

/** A page of an entry of the menu that has several parts. */
export function EntryPage({ entry, title = entries[entry].title, facts, counts, search, children, ...page }: EntryPageProps) {
  const markOf = useMarks()
  const tabs = tabsOf(entry).map((tab) => (search ? { ...tab, link: { ...tab.link, search } as LinkProps } : tab))
  return (
    <Page title={title} {...page}>
      {facts}
      <Tabs label={entries[entry].title} tabs={tabs} current={page.tab} counts={counts} markOf={(tab) => markOf(entry, tab)} />
      {children}
    </Page>
  )
}

/** The tab that somebody has opened with the keyboard. The page of it has tabs of its own, and they take the focus. */
let pressed: string | undefined

/**
 * The parts of a page that has several. current is the title of the open one, if that has more
 * addresses than its own. counts says how much there is in one, by its title, and markOf whether
 * something in it is not as it should be.
 */
export function Tabs({ label, tabs, current, counts = {}, markOf }: { label: string; tabs: readonly Tab[]; current?: string; counts?: Record<string, number | undefined>; markOf?: (title: string) => Warning | undefined }) {
  const list = useRef<HTMLElement>(null)
  // Shows the part that is open, where a phone has no space for all of them. A count or a sign that comes later needs space too.
  const known = tabs.map(({ title }) => `${counts[title] ?? ''}${markOf?.(title) ?? ''}`).join()
  useLayoutEffect(() => {
    const open = list.current?.querySelector<HTMLElement>('[aria-current]')
    if (list.current && open) list.current.scrollLeft = open.offsetLeft - (list.current.clientWidth - open.offsetWidth) / 2
  }, [known])
  useLayoutEffect(() => {
    if (!pressed || pressed !== `${label} ${current}`) return
    pressed = undefined
    list.current?.querySelector<HTMLElement>('[aria-current]')?.focus({ preventScroll: true })
  }, [label, current])
  const stop = Math.max(0, tabs.findIndex(({ title }) => title === current))
  return (
    <nav
      ref={list}
      onKeyDown={pressArrow}
      aria-label={label}
      className="relative flex flex-none gap-x-6 overflow-x-auto md:-mt-1 shadow-[inset_0_-1px_0_var(--color-rule-2)] [scrollbar-width:none] max-md:-mx-4 max-md:mask-r-from-[calc(100%-24px)] max-md:pr-6 max-md:pl-4"
    >
      {tabs.map((tab, index) => (
        <Link
          key={tab.title}
          {...tab.link}
          tabIndex={index === stop ? 0 : -1}
          onClick={(event) => {
            // Without a pointer, a click has no place.
            if (event.detail === 0 && index !== stop) pressed = `${label} ${tab.title}`
          }}
          activeOptions={{ exact: true, includeSearch: false }}
          aria-current={tab.title === current ? 'page' : undefined}
          className={`type-name hover:text-bone-1 border-b-2 pt-2.5 pb-2 whitespace-nowrap -outline-offset-2! ${tab.title === current ? 'border-bone-1 text-bone-1' : 'text-bone-2 border-transparent'}`}
          activeProps={{ className: 'border-bone-1! text-bone-1!' }}
        >
          {tab.title}
          {counts[tab.title] ? <span className="type-small text-bone-3 ml-1 font-normal"> {number(counts[tab.title] ?? 0)}</span> : null}
          <WarningMark of={markOf?.(tab.title)} className="ml-1.5 inline-block" />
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
    <section ref={arrive} id={id} aria-label={title} className="flex min-w-0 scroll-mt-16 flex-col [main>:not(nav)+&]:mt-4">
      <RowContext value>
        <div className="border-rule-2 flex min-h-[43px] flex-wrap items-center gap-x-3 gap-y-2 border-b pb-2">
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
export function Rows({ label, children }: { label?: string; children: ReactNode }) {
  const List = label === undefined ? 'div' : 'ul'
  return (
    <RowContext value>
      <List aria-label={label} data-rows className="rows min-w-0">
        {children}
      </List>
    </RowContext>
  )
}

/**
 * Names on the left, and what they mean on the right, with a button or a link if there is one for it. One
 * without a name belongs to the one above.
 */
export function Facts({ facts }: { facts: [name: string, value: ReactNode, action?: ReactNode][] }) {
  return (
    <RowContext value>
      <dl data-rows className="rows">
        {facts.map(([name, value, action], index) => (
          <div key={index} className="grid min-h-9 grid-cols-[var(--label,160px)_1fr_auto] items-baseline gap-x-3 py-2 max-md:grid-cols-[104px_1fr]">
            <dt className="text-bone-3 break-words">{name}</dt>
            <dd className={`min-w-0 break-words ${action ? '' : 'md:col-span-2'}`}>{value}</dd>
            {action && (
              <dd className="max-md:col-start-2">
                <Slot className="flex items-center gap-2 max-md:mt-1 md:-my-1">{action}</Slot>
              </dd>
            )}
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
export function Line({ mark, className = '', children }: { mark: MarkKind; className?: string; children: ReactNode }) {
  return (
    <span className={`flex items-baseline gap-2.5 ${className}`}>
      <Mark kind={mark} />
      <span className={`min-w-0 break-words ${calm.includes(mark) ? 'text-bone-2' : ''}`}>{children}</span>
    </span>
  )
}

/** How much of a limit is used, from 0 to 1. A wide one takes the space that there is. */
export function Meter({ value, label, wide }: { value: number; label: string; wide?: boolean }) {
  const percent = Math.round(Math.min(1, Math.max(0, value)) * 100)
  return (
    <div role="meter" aria-label={label} aria-valuenow={percent} aria-valuemin={0} aria-valuemax={100} className={`bg-ground-3 h-1.5 w-full overflow-hidden rounded-xs ${wide ? '' : 'max-w-24'}`}>
      <div className={`h-full ${percent >= 90 ? 'bg-orange' : 'bg-ash'}`} style={{ width: `${percent}%` }} />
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

/** Says that there is nothing yet, and what to do about it. */
export function Empty({ action, children }: { action?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex flex-col items-start gap-3 py-2">
      <p className="type-sentence text-bone-2">{children}</p>
      {action}
    </div>
  )
}

interface NoteProps {
  /** The first part of it, without a full stop. */
  title: string
  /** Ends the sentence of the title. */
  rest?: ReactNode
  children?: ReactNode
  action?: ReactNode
  mark?: MarkKind
  /** Whether the action comes right after the text, and not at the edge of the page. */
  inline?: boolean
}

/** Something that the user has to know, in a line, with what to do about it. */
export function Note({ title, children, action, mark = 'wrong', inline, rest }: NoteProps) {
  return (
    <div className="type-sentence flex flex-wrap items-start gap-x-5 gap-y-2">
      <div className={`text-bone-2 flex min-w-0 items-baseline gap-2.5 ${inline ? '' : 'flex-1 basis-80'}`}>
        <Mark kind={mark} />
        <div className="min-w-0 break-words">
          <span className="text-bone-1 font-medium">{title}</span>
          {rest && <> {rest}</>}
          {children ? (rest || /[.?!]$/.test(title) ? ' ' : '. ') : null}
          {children}
          {inline && action && (
            <RowContext value>
              <Slot className="ml-3 inline-flex gap-2 max-md:not-has-[.link]:mt-2 max-md:not-has-[.link]:ml-0 max-md:not-has-[.link]:flex max-md:has-[.link]:ml-2">{action}</Slot>
            </RowContext>
          )}
        </div>
      </div>
      {action && !inline && (
        <RowContext value>
          <Slot className="flex flex-wrap items-center gap-2 max-md:pl-4 md:-my-1">{action}</Slot>
        </RowContext>
      )}
    </div>
  )
}

/** Stands where something comes in a moment. It says nothing at first, because most things are there at once. */
export function Waiting() {
  const node = useSession().data?.node?.name
  return (
    <p role="status" className="text-bone-3 opacity-100 transition-opacity delay-400 duration-80 starting:opacity-0">
      Asking {node || 'the node'} …
    </p>
  )
}

export interface Loaded<T> {
  data: T | undefined
  error: unknown
  refetch: () => unknown
}

/**
 * Shows data once it is there, and what is wrong if it cannot be loaded. waiting stands there until then,
 * such as a table without rows. For a whole page, its head stands there, too.
 */
export function Load<T>({ from, waiting = <Waiting />, page, children }: { from: Loaded<T>; waiting?: ReactNode; page?: Pick<PageProps, 'title' | 'path'>; children: (data: T) => ReactNode }) {
  // What is gone must not look as if it was still there.
  const gone = from.error && ConnectError.from(from.error).code === Code.NotFound
  if (from.data !== undefined && !gone) return children(from.data)
  const inPage = (content: ReactNode) => (page ? <Page {...page}>{content}</Page> : content)
  if (from.error) {
    return inPage(
      <Note title="This cannot be loaded" action={<Button word="Try again" onClick={() => from.refetch()} />}>
        {messageOf(from.error)}
      </Note>,
    )
  }
  return inPage(waiting)
}
