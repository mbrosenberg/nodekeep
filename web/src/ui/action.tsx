import { Link, type LinkProps } from '@tanstack/react-router'
import { type ComponentProps, type MouseEvent, type ReactNode, type Ref, use, useId, useLayoutEffect, useRef } from 'react'
import type { Change } from '../api'
import type { Run } from '../gen/nodekeep/v1/change_pb'
import { type About, useRunAbout } from '../runs'
import { pressArrow } from './arrows'
import { number } from './format'
import { Icon } from './icons'
import { LiveContext } from './live-context'
import { Mark } from './mark'
import { Menu } from './menu'
import { MenuContext } from './menu-context'
import { useWide } from './use-wide'
import { usePropose, useRetry, useUndo } from './propose'
import { type Doing, receiptText, SlotContext, useDoing, useLostDoings, usePlace } from './receipts'
import { RowContext } from './row-context'
import type { Then } from './way-back'
import { doingOf, type Kind, styleOf, type Word } from './words'

const base = 'type-cell inline-flex items-center justify-center gap-1.5 whitespace-nowrap rounded-md disabled:cursor-not-allowed'
const kinds: Record<Kind, string> = {
  filled: 'border border-bone-1 bg-bone-1 font-semibold text-ground-1 not-disabled:hover:border-filled-hover not-disabled:hover:bg-filled-hover not-disabled:active:border-filled-pressed not-disabled:active:bg-filled-pressed disabled:border-rule-2 disabled:bg-transparent disabled:text-bone-4',
  outlined: 'border border-edge font-medium text-bone-1 not-disabled:hover:bg-ground-3 not-disabled:active:bg-ground-2 aria-pressed:bg-ground-3 disabled:border-rule-2 disabled:text-bone-4',
  plain: 'font-medium text-bone-2 not-disabled:hover:bg-ground-3 not-disabled:active:bg-ground-2 aria-pressed:bg-ground-3 disabled:text-bone-4',
  link: 'link target disabled:text-bone-4',
}

// A plain button has no edge, so its word is in line with the edge of the table.
const hanging = '@min-[640px]:[[data-main]:last-child>&:last-child]:-mr-2 @max-[640px]:[[data-main]>&:first-child]:-ml-2'

// What takes something away is the last entry, below a line.
const entry = 'type-cell flex min-h-8 w-full items-center gap-2 whitespace-nowrap rounded-md px-2.5 text-left text-bone-1 hover:bg-ground-3 focus-visible:bg-ground-3 -outline-offset-2! disabled:text-bone-4 max-md:min-h-11'
const lastEntry = 'relative not-first:mt-[9px] not-first:before:absolute not-first:before:inset-x-0 not-first:before:-top-[5px] not-first:before:h-px not-first:before:bg-rule-1'

/** The look of a button with a word, where it stands. */
function useLook(word: Word, wanted?: Kind) {
  const inRow = use(RowContext)
  const inMenu = use(MenuContext)
  if (inMenu) return `${entry} ${word === 'Remove' ? lastEntry : ''}`
  const usual = styleOf(word).kind ?? 'outlined'
  const kind = wanted ?? (inRow && usual === 'filled' ? 'outlined' : usual)
  const height = `${inRow ? 'min-h-7' : 'min-h-8'} ${kind === 'link' ? 'max-md:min-h-0' : 'max-md:min-h-10'}`
  const space = kind === 'link' ? '' : kind === 'plain' ? `px-2 ${inRow ? hanging : ''}` : inRow ? 'px-2.5 max-md:px-3.5' : 'px-3 max-md:px-3.5'
  return `${base} ${kinds[kind]} ${space} ${height}`
}

/** What a button is in a menu. */
const useRole = () => (use(MenuContext) ? 'menuitem' : undefined)

function Face({ word, away }: { word: Word; away?: boolean }) {
  const inMenu = use(MenuContext)
  return (
    <>
      {styleOf(word).plus && !inMenu && <Icon name="plus" size={14} className="-ml-0.5" />}
      {word}
      {away && <Icon name="out" size={12} />}
    </>
  )
}

interface ButtonProps {
  word: Word
  /** Sends the form around the button. */
  submit?: boolean
  /** Says more than the word, for people who cannot see what is around the button. */
  label?: string
  onClick?: () => void
  disabled?: boolean
  /** Whether a press of it is on its way, so that another one does nothing. It keeps the keyboard meanwhile, which a disabled one loses. */
  busy?: boolean
  pressed?: boolean
  /** Another look than the word has elsewhere. */
  kind?: Kind
  className?: string
  ref?: Ref<HTMLButtonElement>
}

const ignore = (event: MouseEvent) => event.preventDefault()

export function Button({ ref, word, submit, label, onClick, disabled, busy, pressed, kind, className = '' }: ButtonProps) {
  return (
    <button ref={ref} role={useRole()} type={submit ? 'submit' : 'button'} aria-label={label} className={`${useLook(word, kind)} ${className}`} onClick={busy ? ignore : onClick} disabled={disabled} aria-disabled={busy || undefined} aria-pressed={pressed}>
      <Face word={word} />
    </button>
  )
}

/** A link inside Nodekeep that looks like a button. */
export function ButtonLink({ word, label, kind, ...link }: { word: Word; label?: string; kind?: Kind } & LinkProps) {
  return (
    <Link role={useRole()} aria-label={label} {...link} className={useLook(word, kind)}>
      <Face word={word} />
    </Link>
  )
}

interface ServerLinkProps {
  word: Word
  href: string
  label?: string
  /** Opens a new tab, for a page that does not belong to Nodekeep. */
  away?: boolean
  className?: string
}

/** A link to a page of the server, such as the sign-in, or to an app. */
export function ServerLink({ word, href, label, away, className = '' }: ServerLinkProps) {
  return (
    <a href={href} role={useRole()} aria-label={label} target={away ? '_blank' : undefined} rel={away ? 'noreferrer' : undefined} className={`${useLook(word)} ${className}`}>
      <Face word={word} away={away} />
    </a>
  )
}

interface ChangeButtonProps {
  word: Word
  change: Change
  /** What the button acts on, for people who cannot see its row. */
  subject: string
  kind?: Kind
  /** Where to go once it is done, if this page makes no sense any more. */
  then?: Then
}

export function ChangeButton({ word, change, subject, kind, then }: ChangeButtonProps) {
  const propose = usePropose(then, undefined, word)
  const isLive = use(LiveContext)
  // The line of the run says what the page is for now.
  if (isLive && (kind ?? styleOf(word).kind) === 'filled') return null
  return <Button word={word} label={`${word} ${subject}`} kind={kind} busy={propose.isPending} onClick={() => propose.mutate(change)} />
}

/** Looks like a link, but shows something on the page or next to it. */
export function LinkButton({ className = '', ...button }: Omit<ComponentProps<'button'>, 'type'>) {
  return <button type="button" {...button} className={`link target text-left ${className}`} />
}

interface UndoButtonProps {
  run: Run
  kind?: Kind
}

/** Takes back what a run has done. */
export function UndoButton({ run, kind }: UndoButtonProps) {
  const undo = useUndo()
  return <Button word="Undo" label={`Undo ${run.title}`} kind={kind} busy={undo.isPending} onClick={() => undo.mutate(run)} />
}

/** Tries once more what a run, given by its ID, could not do. */
export function RetryButton({ run, subject, kind }: { run: string; subject: string; kind?: Kind }) {
  const retry = useRetry()
  return <Button word="Try again" label={`Try again: ${subject}`} kind={kind} busy={retry.isPending} onClick={() => retry.mutate(run)} />
}

/** A quick action that goes on, in the place of its button. */
function Busy({ doing }: { doing: Doing }) {
  return (
    <span data-busy className="text-bone-3 border-rule-2 inline-flex min-h-7 max-w-80 min-w-0 items-center gap-2 rounded-md border px-2.5 font-medium">
      <Mark kind={doing.waitsFor ? 'waits' : 'running'} />
      <span className="min-w-0 truncate">{doing.waitsFor ? `Waits for ${doing.waitsFor}` : doingOf(doing.word)}</span>
    </span>
  )
}

/** What a quick action leaves for a moment, with the way back. A phone shows it in the line above its bar. */
export function Receipt({ doing }: { doing: Doing }) {
  const { done } = doing
  if (!done) return null
  return (
    <span data-receipt className="text-bone-2 animate-receipt inline-flex min-h-7 max-w-full min-w-0 items-center gap-2">
      <Mark kind="done" />
      <span className="min-w-0 truncate">{receiptText(doing)}</span>
      {done.canUndo && <UndoButton run={done} kind="link" />}
    </span>
  )
}

const DoingView = ({ doing }: { doing: Doing }) => (doing.done ? <Receipt doing={doing} /> : <Busy doing={doing} />)

/** What goes on without a place on the page, for the header of the page. */
export function LostDoings() {
  const wide = useWide()
  return useLostDoings().filter(({ done }) => wide || !done).map((doing) => <DoingView key={doing.key} doing={doing} />)
}

interface SlotProps {
  /** For a page that begins something outside of it, such as from a row, and wants to see that here. */
  id?: string
  /** What the buttons are about. While a run changes that, its row says so, and they are not there. */
  about?: About
  /** Leaves the buttons where they are, and stands next to them. */
  beside?: boolean
  /** Stands next to them, also while something else takes their place. */
  rest?: ReactNode
  className?: string
  children?: ReactNode
}

/** The place of some buttons. What they begin is seen there. */
export function Slot({ id: known, about, beside, rest, className = '', children }: SlotProps) {
  const own = useId()
  const id = known ?? own
  const box = useRef<HTMLDivElement>(null)
  const doing = useDoing(id)
  const isLive = useRunAbout(about) !== undefined
  const wide = useWide()
  // A phone has its receipts in the line above its bar. And the row of what a run changes says that already.
  const shown = doing && !(doing.done ? !wide : isLive && !beside && !doing.waitsFor) ? doing : undefined
  const isBusy = shown !== undefined
  usePlace(id, about)
  // A button that makes room must not take the keyboard with it.
  useLayoutEffect(() => {
    const element = box.current
    if (!isBusy || !element || (document.activeElement !== document.body && document.activeElement !== null)) return
    element.focus({ preventScroll: true })
    return () => {
      if (document.activeElement === element) queueMicrotask(() => element.querySelector<HTMLElement>('a, button')?.focus())
    }
  }, [isBusy])
  return (
    <SlotContext value={id}>
      <div ref={box} tabIndex={-1} className={`outline-none ${className}`}>
        {shown && <DoingView doing={shown} />}
        {(beside || (!shown && !isLive)) && children}
        {!isLive && rest}
      </div>
    </SlotContext>
  )
}

interface ActionsProps {
  about?: About
  /** What the row is, for the name of its menu. Only needed with more. */
  of?: string
  /** Everything else that somebody can do with it, as buttons and links in a menu. What removes it is the last one. */
  more?: ReactNode
  /** The one button that the state of the row calls for. */
  children?: ReactNode
}

/** The buttons of a row: at most one with a word, and a menu. */
export function Actions({ about, of = '', more, children }: ActionsProps) {
  return (
    <Slot about={about} rest={more && <Menu label={of}>{more}</Menu>} className="flex items-center gap-1 @max-[640px]:justify-between @max-[640px]:[&_[aria-haspopup]]:ml-auto @min-[640px]:justify-end">
      {children && (
        <span data-main className="flex items-center gap-1 empty:hidden">
          {children}
        </span>
      )}
    </Slot>
  )
}

interface FiltersProps {
  /** What they choose, for people who cannot see what is around them. */
  label: string
  filters: readonly { title: string; count?: number }[]
  chosen: number
  onChoose: (index: number) => void
}

/** Shows a part of a list, or the same in another way. One of them is always chosen. */
export function Filters({ label, filters, chosen, onChoose }: FiltersProps) {
  return (
    <div role="group" aria-label={label} onKeyDown={pressArrow} className="border-rule-2 inline-flex flex-wrap gap-px rounded-md border p-px">
      {filters.map(({ title, count }, index) => (
        <button
          key={title}
          type="button"
          aria-pressed={index === chosen}
          tabIndex={index === Math.max(chosen, 0) ? 0 : -1}
          onClick={() => onChoose(index)}
          className="text-bone-2 hover:bg-ground-2 aria-pressed:bg-ground-3 aria-pressed:text-bone-1 min-h-6 rounded-[3px] px-2.5 font-medium whitespace-nowrap max-md:min-h-10"
        >
          {title}
          {count !== undefined && <span className="type-small text-bone-3 ml-0.5 font-normal"> {number(count)}</span>}
        </button>
      ))}
    </div>
  )
}
