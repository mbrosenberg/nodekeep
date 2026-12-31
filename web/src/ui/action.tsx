import { Link, type LinkProps } from '@tanstack/react-router'
import { type ReactNode, use } from 'react'
import type { Change } from '../api'
import { number } from './format'
import { Icon, type IconName } from './icons'
import { usePropose } from './propose'
import { RowContext } from './row-context'
import type { Then } from './way-back'

/**
 * Filled is the one action that the page is for now. Outlined is every other one that changes the
 * server. Plain is what is not urgent, and a link leads to more of the same.
 */
type Kind = 'filled' | 'outlined' | 'plain' | 'link'

interface Style {
  kind?: Kind
  /** Tells that it adds something, with a sign. */
  plus?: boolean
}

/**
 * The words on buttons. Each action has one name everywhere, and one look. A button can
 * only have a name from this list.
 */
const words = {
  'Apply patch': { kind: 'filled' },
  Update: { kind: 'filled' },
  'Update all': { kind: 'filled' },
  'Apply all patches': { kind: 'filled' },
  'Apply selected': { kind: 'filled' },
  Accept: { kind: 'plain' },
  'Accept selected': { kind: 'plain' },
  Fix: { kind: 'filled' },
  'Fix all': { kind: 'filled' },
  'Fix selected': { kind: 'filled' },
  Keep: { kind: 'filled' },
  Save: { kind: 'filled' },
  'Add app': { kind: 'filled', plus: true },
  'Add secret': { kind: 'filled', plus: true },
  'Add file': { kind: 'filled', plus: true },
  'Add folder': {},
  'Choose folder': {},
  'Write text': {},
  Rename: {},
  Move: {},
  Replace: {},
  'Keep both': {},
  'Add address': { kind: 'filled', plus: true },
  'Add name': { kind: 'filled', plus: true },
  'Add person': { kind: 'filled', plus: true },
  'Add group': { kind: 'filled', plus: true },
  'Add key': { kind: 'filled', plus: true },
  'Add rule': { kind: 'filled', plus: true },
  'Add job': { kind: 'filled', plus: true },
  'Add playbook': { kind: 'filled', plus: true },
  'Add mail server': { kind: 'filled', plus: true },
  'Add place': { kind: 'filled', plus: true },
  'Swap places': {},
  'Use disk': { kind: 'filled' },
  'Move data': { kind: 'filled' },
  Allow: {},
  Block: {},
  Unblock: {},
  'Turn on': { kind: 'filled' },
  'Turn off': {},
  Continue: { kind: 'filled' },
  Back: { kind: 'plain' },
  'Sign in with passkey': { kind: 'filled' },
  'Back up': { kind: 'filled' },
  Restore: { kind: 'filled' },
  Scan: {},
  Check: {},
  Test: {},
  Run: {},
  Play: {},
  Restart: {},
  Renew: {},
  Stop: {},
  Start: {},
  'Shut down': {},
  Undo: {},
  'Go back': {},
  Remove: {},
  'Clean up': {},
  'Take over': {},
  Change: {},
  'Edit compose.yaml': {},
  'Open logs': {},
  'Open terminal': {},
  'Show value': { kind: 'link' },
  'Make passkey link': {},
  Show: { kind: 'link' },
  'Show files': {},
  'Connect GitHub': {},
  Open: {},
  Discard: { kind: 'plain' },
  End: {},
  Cancel: { kind: 'plain' },
  Copy: {},
  Copied: {},
  Download: {},
  'Only problems': {},
  Follow: {},
  'Show older': { kind: 'link' },
  'Show more': { kind: 'link' },
  'Show all': { kind: 'link' },
  Hide: { kind: 'plain' },
  'Try again': {},
  'That was me': { kind: 'plain' },
  'Sign out': { kind: 'plain' },
  'Sign out everywhere': {},
  OK: { kind: 'filled' },
} satisfies Record<string, Style>

export type Word = keyof typeof words

const styleOf = (word: Word): Style => words[word]

/** For buttons without space for their word. */
const signs: Partial<Record<Word, IconName>> = { 'Back up': 'archive', Remove: 'bin', Restart: 'restart', Start: 'play', Stop: 'stop' }

const base = 'type-cell inline-flex items-center justify-center gap-1.5 whitespace-nowrap rounded-md disabled:cursor-not-allowed max-md:min-h-10'
const kinds: Record<Kind, string> = {
  filled: 'border border-bone-1 bg-bone-1 font-semibold text-ground-1 not-disabled:hover:border-filled-hover not-disabled:hover:bg-filled-hover not-disabled:active:border-filled-pressed not-disabled:active:bg-filled-pressed disabled:border-rule-2 disabled:bg-transparent disabled:text-bone-4',
  outlined: 'border border-edge font-medium text-bone-1 not-disabled:hover:bg-ground-3 not-disabled:active:bg-ground-2 aria-pressed:bg-ground-3 disabled:border-rule-2 disabled:text-bone-4',
  plain: 'font-medium text-bone-2 not-disabled:hover:bg-ground-3 not-disabled:active:bg-ground-2 aria-pressed:bg-ground-3 disabled:text-bone-4',
  link: 'link disabled:text-bone-4',
}

/** The look of a button with a word, where it stands. */
function useLook(word: Word, wanted?: Kind) {
  const inRow = use(RowContext)
  const usual = styleOf(word).kind ?? 'outlined'
  const kind = wanted ?? (inRow && usual === 'filled' ? 'outlined' : usual)
  const space = kind === 'link' ? '' : kind === 'plain' ? 'px-2' : inRow ? 'px-2.5 max-md:px-3.5' : 'px-3 max-md:px-3.5'
  return `${base} ${kinds[kind]} ${space} ${inRow ? 'min-h-7' : 'min-h-8'}`
}

function Face({ word, away }: { word: Word; away?: boolean }) {
  return (
    <>
      {styleOf(word).plus && <Icon name="plus" size={14} className="-ml-0.5" />}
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
  pressed?: boolean
  /** Another look than the word has elsewhere. */
  kind?: Kind
  className?: string
}

export function Button({ word, submit, label, onClick, disabled, pressed, kind, className = '' }: ButtonProps) {
  return (
    <button type={submit ? 'submit' : 'button'} aria-label={label} className={`${useLook(word, kind)} ${className}`} onClick={onClick} disabled={disabled} aria-pressed={pressed}>
      <Face word={word} />
    </button>
  )
}

/** A link inside Nodekeep that looks like a button. */
export function ButtonLink({ word, label, kind, ...link }: { word: Word; label?: string; kind?: Kind } & LinkProps) {
  return (
    <Link aria-label={label} {...link} className={useLook(word, kind)}>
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
    <a href={href} aria-label={label} target={away ? '_blank' : undefined} rel={away ? 'noreferrer' : undefined} className={`${useLook(word)} ${className}`}>
      <Face word={word} away={away} />
    </a>
  )
}

interface ChangeButtonProps {
  word: Word
  change: Change
  /** What the button acts on, for people who cannot see its row. */
  subject: string
  /** Shows a sign in place of the word, where there is one. */
  compact?: boolean
  kind?: Kind
  /** Where to go once it is done, if this page makes no sense any more. */
  then?: Then
}

export function ChangeButton({ word, change, subject, compact, kind, then }: ChangeButtonProps) {
  const propose = usePropose(then)
  const sign = compact && signs[word]
  const props = { label: `${word} ${subject}`, disabled: propose.isPending, onClick: () => propose.mutate(change) }
  if (!sign) return <Button word={word} kind={kind} {...props} />
  return (
    <button
      type="button"
      aria-label={props.label}
      title={word}
      disabled={props.disabled}
      onClick={props.onClick}
      className="text-bone-2 not-disabled:hover:bg-ground-3 not-disabled:active:bg-ground-2 disabled:text-bone-4 inline-flex size-7 flex-none items-center justify-center rounded-md max-md:size-10"
    >
      <Icon name={sign} />
    </button>
  )
}

export function Actions({ children }: { children: ReactNode }) {
  return <div className="flex flex-wrap items-center gap-1 md:justify-end lg:flex-nowrap">{children}</div>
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
    <div role="group" aria-label={label} className="border-rule-2 inline-flex flex-wrap gap-px rounded-md border p-px">
      {filters.map(({ title, count }, index) => (
        <button
          key={title}
          type="button"
          aria-pressed={index === chosen}
          onClick={() => onChoose(index)}
          className="text-bone-2 hover:bg-ground-2 aria-pressed:bg-ground-3 aria-pressed:text-bone-1 min-h-6 rounded-[3px] px-2.5 font-medium whitespace-nowrap max-md:min-h-9"
        >
          {title}
          {count !== undefined && <span className="type-small text-bone-3 ml-0.5 font-normal"> {number(count)}</span>}
        </button>
      ))}
    </div>
  )
}

interface FoldProps {
  open: boolean
  /** The id of what it shows and hides. */
  controls: string
  onToggle: () => void
  children: ReactNode
}

/** The title of an entry that shows and hides what belongs to it. */
export function Fold({ open, controls, onToggle, children }: FoldProps) {
  return (
    <button type="button" aria-expanded={open} aria-controls={open ? controls : undefined} onClick={onToggle} className="group/fold flex min-h-10 min-w-0 flex-[1_1_210px] items-center gap-2 text-left">
      <Icon name="chevron" size={12} className={`text-bone-3 group-hover/fold:text-bone-1 ${open ? 'rotate-90' : ''}`} />
      {children}
    </button>
  )
}
