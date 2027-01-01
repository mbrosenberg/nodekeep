import { Link, type LinkProps } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import type { Change } from '../api'
import { Icon, type IconName } from './icons'
import { usePropose } from './propose'
import type { Then } from './way-back'

interface Style {
  look?: 'primary'
  icon?: IconName
}

/**
 * The words on buttons. Each action has one name everywhere, and one look. A button can
 * only have a name from this list.
 */
const words = {
  'Apply patch': { look: 'primary' },
  Update: { look: 'primary' },
  'Update all': { look: 'primary' },
  'Apply all patches': { look: 'primary' },
  'Apply selected': { look: 'primary' },
  Accept: {},
  'Accept selected': {},
  Fix: { look: 'primary' },
  'Fix all': { look: 'primary' },
  'Fix selected': { look: 'primary' },
  Keep: { look: 'primary' },
  Save: { look: 'primary' },
  'Add app': { look: 'primary', icon: 'plus' },
  'Add secret': { look: 'primary', icon: 'plus' },
  'Add file': { look: 'primary', icon: 'plus' },
  'Add folder': { icon: 'folder' },
  'Choose folder': {},
  'Write text': {},
  Rename: {},
  Move: {},
  Replace: {},
  'Keep both': {},
  'Add address': { look: 'primary', icon: 'plus' },
  'Add name': { look: 'primary', icon: 'plus' },
  'Add person': { look: 'primary', icon: 'plus' },
  'Add group': { look: 'primary', icon: 'plus' },
  'Add key': { look: 'primary', icon: 'plus' },
  'Add rule': { look: 'primary', icon: 'plus' },
  'Add job': { look: 'primary', icon: 'plus' },
  'Add playbook': { look: 'primary', icon: 'plus' },
  'Add mail server': { look: 'primary', icon: 'plus' },
  'Add place': { look: 'primary', icon: 'plus' },
  'Swap places': {},
  'Use disk': { look: 'primary' },
  'Move data': { look: 'primary' },
  Allow: {},
  Block: {},
  Unblock: {},
  'Turn on': { look: 'primary' },
  'Turn off': {},
  Continue: { look: 'primary' },
  Back: {},
  'Sign in with passkey': { look: 'primary', icon: 'key' },
  'Back up': { look: 'primary', icon: 'backups' },
  Restore: { look: 'primary' },
  Scan: { icon: 'security' },
  Check: { icon: 'check' },
  Test: { icon: 'play' },
  Run: { icon: 'play' },
  Play: { icon: 'play' },
  Restart: { icon: 'restart' },
  Renew: { icon: 'restart' },
  Stop: { icon: 'stop' },
  Start: { icon: 'play' },
  'Shut down': { icon: 'power' },
  Undo: {},
  'Go back': {},
  Remove: { icon: 'trash' },
  'Remove now': {},
  'Clean up': { icon: 'trash' },
  'Take over': {},
  Change: {},
  'Edit compose.yaml': { icon: 'file' },
  'Open logs': { icon: 'history' },
  'Open terminal': { icon: 'terminal' },
  'Show value': {},
  'Make passkey link': { icon: 'key' },
  Show: {},
  'Show files': { icon: 'folder' },
  'Connect GitHub': { icon: 'github' },
  Open: { icon: 'open' },
  Discard: {},
  End: {},
  Cancel: {},
  Copy: {},
  Copied: { icon: 'check' },
  Download: { icon: 'down' },
  'Only problems': {},
  Follow: {},
  'Show older': {},
  'Show more': {},
  'Show all': {},
  Hide: {},
  'Try again': {},
  'That was me': {},
  'Sign out': {},
  'Sign out everywhere': {},
  OK: { look: 'primary' },
} satisfies Record<string, Style>

export type Word = keyof typeof words

const styleOf = (word: Word): Style => words[word]

const base =
  'inline-flex min-h-9 items-center justify-center gap-2 rounded-[7px] border px-3 text-[13px] leading-tight font-medium whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-50 max-md:min-h-11'
const looks = {
  primary: 'border-primary bg-primary text-on-primary hover:brightness-110',
  secondary: 'border-line bg-raised text-ink hover:border-muted',
}

function lookOf(word: Word, className: string, quiet = false, primary = false) {
  return `${base} ${looks[(quiet ? undefined : primary ? 'primary' : styleOf(word).look) ?? 'secondary']} ${className}`
}

/** The sign on the button with a word, if it has one. */
export function Sign({ word }: { word: Word }) {
  const { icon } = styleOf(word)
  return icon && <Icon name={icon} size={15} />
}

function Face({ word }: { word: Word }) {
  return (
    <>
      <Sign word={word} />
      {word}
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
  /** Leaves the look of the most important button to another one. */
  quiet?: boolean
  /** Has the look of the most important button here, although the word does not have it everywhere. */
  primary?: boolean
  className?: string
}

export function Button({ word, submit, label, onClick, disabled, pressed, quiet, primary, className = '' }: ButtonProps) {
  return (
    <button type={submit ? 'submit' : 'button'} aria-label={label} className={lookOf(word, `${className} ${pressed ? 'border-primary!' : ''}`, quiet, primary)} onClick={onClick} disabled={disabled} aria-pressed={pressed}>
      <Face word={word} />
    </button>
  )
}

/** A link inside Nodekeep that looks like a button. */
export function ButtonLink({ word, label, quiet, ...link }: { word: Word; label?: string; quiet?: boolean } & LinkProps) {
  return (
    <Link aria-label={label} {...link} className={lookOf(word, '', quiet)}>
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
    <a href={href} aria-label={label} target={away ? '_blank' : undefined} rel={away ? 'noreferrer' : undefined} className={lookOf(word, className)}>
      <Face word={word} />
    </a>
  )
}

interface ChangeButtonProps {
  word: Word
  change: Change
  /** What the button acts on, for people who cannot see its row. */
  subject: string
  /** Shows the icon alone. */
  compact?: boolean
  /** For one of many in a table. */
  quiet?: boolean
  primary?: boolean
  /** Where to go once it is done, if this page makes no sense any more. */
  then?: Then
}

export function ChangeButton({ word, change, subject, compact, quiet, primary, then }: ChangeButtonProps) {
  const propose = usePropose(then)
  const { icon } = styleOf(word)
  const props = { label: `${word} ${subject}`, disabled: propose.isPending, onClick: () => propose.mutate(change) }
  if (!compact || !icon) return <Button word={word} quiet={quiet} primary={primary} {...props} />
  return (
    <button
      type="button"
      aria-label={props.label}
      title={word}
      disabled={props.disabled}
      onClick={props.onClick}
      className="text-muted hover:bg-soft hover:text-ink inline-flex size-8 items-center justify-center rounded-md disabled:opacity-40 max-md:size-11"
    >
      <Icon name={icon} size={17} />
    </button>
  )
}

export function Actions({ children }: { children: ReactNode }) {
  return <div className="flex flex-wrap items-center gap-1 md:justify-end lg:flex-nowrap">{children}</div>
}

/** Shows a part of a list. One filter is always chosen. */
export function Filters({ filters, chosen, onChoose }: { filters: string[]; chosen: number; onChoose: (index: number) => void }) {
  return filters.map((title, index) => (
    <button
      key={index}
      type="button"
      aria-pressed={index === chosen}
      onClick={() => onChoose(index)}
      className="border-line text-muted hover:text-ink aria-pressed:border-primary aria-pressed:text-ink min-h-8 rounded-full border px-3 whitespace-nowrap max-md:min-h-11"
    >
      {title}
    </button>
  ))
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
    <button type="button" aria-expanded={open} aria-controls={open ? controls : undefined} onClick={onToggle} className="hover:text-primary flex min-h-11 min-w-0 flex-[1_1_210px] items-center gap-3.5 text-left">
      <Icon name="arrow" size={14} className={`text-muted flex-none ${open ? 'rotate-90' : ''}`} />
      {children}
    </button>
  )
}
