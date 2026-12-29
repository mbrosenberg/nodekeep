import { Link, type LinkProps } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import type { Change } from '../api'
import { Icon, type IconName } from './icons'
import { usePropose } from './propose'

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
  Fix: { look: 'primary' },
  Save: { look: 'primary' },
  'Confirm with passkey': { look: 'primary', icon: 'key' },
  'Sign in with passkey': { look: 'primary', icon: 'key' },
  Scan: { icon: 'security' },
  Check: { icon: 'check' },
  Restart: { icon: 'restart' },
  Stop: { icon: 'stop' },
  Start: { icon: 'play' },
  Undo: {},
  Open: {},
  Cancel: {},
  Download: { icon: 'down' },
  'Only problems': {},
  'Show older': {},
  'Try again': {},
  'Sign out': {},
} satisfies Record<string, Style>

export type Word = keyof typeof words

const styleOf = (word: Word): Style => words[word]

const base =
  'inline-flex min-h-9 items-center justify-center gap-2 rounded-[7px] border px-3 text-[13px] leading-tight font-medium whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-50 max-md:min-h-11'
const looks = {
  primary: 'border-primary bg-primary text-on-primary hover:brightness-110',
  secondary: 'border-line bg-raised text-ink hover:border-muted',
}

function lookOf(word: Word, className: string) {
  return `${base} ${looks[styleOf(word).look ?? 'secondary']} ${className}`
}

function Face({ word }: { word: Word }) {
  const { icon } = styleOf(word)
  return (
    <>
      {icon && <Icon name={icon} size={15} />}
      {word}
    </>
  )
}

interface ButtonProps {
  word: Word
  /** Says more than the word, for people who cannot see what is around the button. */
  label?: string
  onClick?: () => void
  disabled?: boolean
  pressed?: boolean
  className?: string
}

export function Button({ word, label, onClick, disabled, pressed, className = '' }: ButtonProps) {
  return (
    <button type="button" aria-label={label} className={lookOf(word, `${className} ${pressed ? 'border-primary!' : ''}`)} onClick={onClick} disabled={disabled} aria-pressed={pressed}>
      <Face word={word} />
    </button>
  )
}

/** A link inside Nodekeep that looks like a button. */
export function ButtonLink({ word, className = '', ...link }: { word: Word; className?: string } & LinkProps) {
  return (
    <Link {...link} className={lookOf(word, className)}>
      <Face word={word} />
    </Link>
  )
}

/** A link to a page of the server, such as the sign-in. */
export function ServerLink({ word, href, className = '' }: { word: Word; href: string; className?: string }) {
  return (
    <a href={href} className={lookOf(word, className)}>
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
}

export function ChangeButton({ word, change, subject, compact }: ChangeButtonProps) {
  const propose = usePropose()
  const { icon } = styleOf(word)
  const props = { label: `${word} ${subject}`, disabled: propose.isPending, onClick: () => propose.mutate(change) }
  if (!compact || !icon) return <Button word={word} {...props} />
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
  return <div className="flex flex-wrap items-center gap-1 md:justify-end">{children}</div>
}
