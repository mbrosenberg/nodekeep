import { Fragment, useId, useState, type ComponentProps, type ReactNode } from 'react'
import { dotColors, usageTone, type Tone } from '../lib/tones'
import { Icon, type IconName } from './Icon'
import { Link } from './Link'

export function Dot({ tone }: { tone: Tone }) {
  return <span aria-hidden="true" data-tone={tone} className={`inline-block size-[7px] shrink-0 rounded-full ${dotColors[tone]}`} />
}

/** The dot of something that is in progress. Its ring moves unless the user has asked for less motion. */
export function LiveDot() {
  return (
    <span aria-hidden="true" data-live className="relative inline-block size-2 shrink-0">
      <span className={`absolute inset-0 rounded-full ${dotColors.ok}`} />
      <span className="absolute -inset-1 rounded-full border-[1.5px] border-current opacity-0 motion-safe:animate-ring" />
    </span>
  )
}

const pillColors: Record<Tone, string> = {
  ok: 'border-emerald/30 bg-emerald/10 text-mint',
  info: 'border-sky/30 bg-sky/10 text-sky',
  warn: 'border-amber/35 bg-amber/10 text-gold',
  fail: 'border-red/35 bg-red/10 text-rose',
  muted: 'border-line bg-raised/60 text-muted',
}

export function Pill({ tone, icon, children }: { tone: Tone; icon?: IconName; children: ReactNode }) {
  return (
    <span className={`inline-flex h-6 items-center gap-1.5 rounded-full border px-2.5 text-[12px] leading-none font-medium whitespace-nowrap ${pillColors[tone]}`}>
      {icon ? <Icon name={icon} className="size-3" /> : <span aria-hidden="true" className="size-1.5 rounded-full bg-current" />}
      {children}
    </span>
  )
}

/** A number next to the name of something. detail says what it counts, for screen readers. */
export function Badge({ tone, detail, children }: { tone: Tone; detail?: string; children: ReactNode }) {
  return (
    <span className={`inline-flex h-5 min-w-5 items-center justify-center rounded-full border px-1.5 text-[11px] leading-none font-semibold ${pillColors[tone]}`}>
      {children}
      {detail && <span className="sr-only"> {detail}</span>}
    </span>
  )
}

/** A change from one version to the next, which stands out because it asks for an action. */
export function Version({ from, to }: { from: string; to: string }) {
  return (
    <span className="inline-flex h-6 max-w-full items-center gap-1.5 rounded-md border border-amber/35 bg-amber/10 px-2 font-mono text-[12px] leading-none font-medium whitespace-nowrap text-gold">
      <span className="truncate opacity-70">{from}</span>
      <span aria-hidden="true" className="opacity-70">
        →
      </span>
      <span className="sr-only">to</span>
      <span className="truncate">{to}</span>
    </span>
  )
}

const barColors: Record<Tone, string> = { ok: 'bg-emerald', info: 'bg-sky', warn: 'bg-amber', fail: 'bg-red', muted: 'bg-faint' }

const buttonColors = {
  primary: 'border border-emerald bg-emerald font-semibold text-[#03150d] hover:bg-mint disabled:border-emerald/0 disabled:bg-emerald/35',
  mint: 'border border-emerald/35 bg-emerald/10 font-medium text-mint hover:bg-emerald/18 disabled:opacity-50',
  danger: 'border border-red/40 bg-red/12 font-semibold text-rose hover:bg-red/20 disabled:opacity-50',
  secondary: 'border border-line bg-raised/60 font-medium text-ink hover:border-line-strong hover:bg-raised disabled:text-faint disabled:hover:border-line',
  ghost: 'border border-transparent font-medium text-muted hover:text-ink disabled:text-faint',
}

export type ButtonKind = keyof typeof buttonColors

function buttonClass(kind: ButtonKind): string {
  return `inline-flex h-[34px] touch-target shrink-0 items-center justify-center gap-1.5 rounded-lg px-3 text-[13px] whitespace-nowrap transition-colors ${buttonColors[kind]}`
}

/** A button that starts an action. It is larger on touchscreens, like all controls. */
export function Button({ kind = 'secondary', icon, children, ...props }: { kind?: ButtonKind; icon?: IconName } & ComponentProps<'button'>) {
  return (
    <button type="button" {...props} className={buttonClass(kind)}>
      {icon && <Icon name={icon} className="size-[14px]" />}
      {children}
    </button>
  )
}

/** A link that looks like a button, for what opens elsewhere. */
export function ButtonLink({ kind = 'secondary', icon, children, ...props }: { kind?: ButtonKind; icon?: IconName } & ComponentProps<'a'>) {
  return (
    <a {...props} className={buttonClass(kind)}>
      {children}
      {icon && <Icon name={icon} className="size-[13px] opacity-70" />}
    </a>
  )
}

/** A link within the application that looks like a button. */
export function LinkButton({ kind = 'secondary', children, ...props }: { kind?: ButtonKind; href: string } & ComponentProps<'a'>) {
  return (
    <Link {...props} className={buttonClass(kind)}>
      {children}
    </Link>
  )
}

/** The class of a button that consists of an icon only. */
export const iconButton = 'grid size-[34px] touch-target min-w-[44px] shrink-0 place-items-center rounded-lg border lg:min-w-0'

export interface FilterOption<T extends string> {
  value: T
  label: string
  count?: number
  tone?: Tone
}

/**
 * A choice between a few filters, with the number of matches for each. On small
 * screens, they stay on one line that scrolls.
 */
export function FilterButtons<T extends string>({ label, options, value, onChange }: { label?: string; options: FilterOption<T>[]; value: T; onChange: (value: T) => void }) {
  return (
    // The padding leaves room for the outline of the focus, which would be cut off.
    <div role="group" aria-label={label} className="scroll-row -m-1 max-w-[calc(100%+8px)] gap-1.5 p-1 lg:flex-wrap lg:overflow-visible">
      {options.map((option) => {
        const pressed = option.value === value
        return (
          <button
            key={option.value}
            type="button"
            aria-pressed={pressed}
            onClick={() => onChange(option.value)}
            className={`inline-flex h-[30px] touch-target shrink-0 items-center gap-1.5 rounded-full border px-3 text-[12.5px] font-medium whitespace-nowrap transition-colors ${
              pressed ? 'border-line-strong bg-raised text-ink' : 'border-line text-muted hover:text-ink'
            }`}
          >
            {option.tone && <Dot tone={option.tone} />}
            {/* The space is for the name of the button. The gap is what separates them on the screen. */}
            {option.label}{' '}
            {option.count !== undefined && <span className={pressed ? 'text-muted' : 'text-faint'}>{option.count}</span>}
          </button>
        )
      })}
    </div>
  )
}

/** A choice between many filters. An empty value stands for all. */
export function Select({ label, all, options, value, onChange }: { label: string; all: string; options: Record<string, string>; value: string; onChange: (value: string) => void }) {
  return (
    <select
      aria-label={label}
      value={value}
      onChange={(event) => onChange(event.target.value)}
      className={`h-[30px] touch-target max-w-full min-w-0 rounded-lg border bg-surface px-2 text-[12.5px] font-medium lg:max-w-[240px] ${value ? 'border-emerald/45 text-ink' : 'border-line text-muted'}`}
    >
      <option value="">{all}</option>
      {Object.entries(options).map(([key, name]) => (
        <option key={key} value={key}>
          {name}
        </option>
      ))}
    </select>
  )
}

/** A field that filters what the page lists. Escape empties it. */
export function FilterField({ placeholder, value, onChange }: { placeholder: string; value: string; onChange: (value: string) => void }) {
  return (
    <label className="flex h-[34px] touch-target w-full items-center gap-2 rounded-lg border border-line bg-rail/70 px-2.5 text-[13px] focus-within:border-emerald/60 sm:w-[264px]">
      <Icon name="search" className="size-[14px] text-faint" />
      <input
        type="search"
        aria-label="Filter"
        placeholder={placeholder}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        onKeyDown={(event) => event.key === 'Escape' && onChange('')}
        className="min-w-0 flex-1 bg-transparent placeholder:text-faint focus:outline-none [&::-webkit-search-cancel-button]:hidden"
      />
    </label>
  )
}

/** Shows how much of a resource is used. */
export function Bar({ percent, label }: { percent: number; label: string }) {
  return (
    <div
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(percent)}
      className="h-1 overflow-hidden rounded-full bg-muted/14"
    >
      <div className={`h-full rounded-full ${barColors[usageTone(percent)]}`} style={{ width: `${percent}%` }} />
    </div>
  )
}

/** Shows that work is in progress, without knowing how much of it is left. */
export function Progress({ label }: { label: string }) {
  return (
    <div role="progressbar" aria-label={label} className="h-1 overflow-hidden rounded-full bg-raised">
      <div className="h-full w-2/5 rounded-full bg-linear-to-r from-emerald to-mint motion-safe:animate-slide motion-reduce:w-full motion-reduce:opacity-60" />
    </div>
  )
}

export function Card({ title, note, actions, children }: { title: string; note?: ReactNode; actions?: ReactNode; children: ReactNode }) {
  return (
    <section aria-label={title} className="min-w-0 rounded-xl border border-line bg-surface">
      <header className="flex min-h-[56px] flex-wrap items-center gap-x-2.5 gap-y-2 px-4 py-3 lg:px-5">
        <h2 className="text-[14px] font-semibold tracking-[-0.005em] whitespace-nowrap">{title}</h2>
        {note && <span className="text-[12.5px] text-faint">{note}</span>}
        {actions && <div className="ml-auto flex max-w-full min-w-0 flex-wrap items-center gap-2">{actions}</div>}
      </header>
      <div className="border-t border-line/70 empty:hidden">{children}</div>
    </section>
  )
}

interface DisclosureProps {
  /** What is inside, in a few words. */
  title: string
  /** The result in one line, such as "8/9 passed · 1 advisory". */
  summary?: ReactNode
  tone?: Tone
  /** Without a frame of its own, for use within a card. */
  plain?: boolean
  children: ReactNode
}

const disclosureIcons: Record<Tone, { icon: IconName; color: string }> = {
  ok: { icon: 'check', color: 'text-mint' },
  info: { icon: 'clock', color: 'text-sky' },
  warn: { icon: 'alert', color: 'text-amber' },
  fail: { icon: 'failed', color: 'text-rose' },
  muted: { icon: 'clock', color: 'text-faint' },
}

/**
 * Details that are hidden until somebody asks for them, behind a line that
 * summarizes them. Checks that pass belong here, so that the page shows what
 * needs attention.
 */
export function Disclosure({ title, summary, tone = 'ok', plain = false, children }: DisclosureProps) {
  const id = useId()
  const [open, setOpen] = useState(false)
  const { icon, color } = disclosureIcons[tone]
  return (
    <section aria-label={title} className={plain ? 'min-w-0' : 'min-w-0 rounded-xl border border-line bg-surface'}>
      <div className="flex flex-wrap items-center gap-x-2 pr-3">
        <button
          type="button"
          aria-expanded={open}
          aria-controls={id}
          onClick={() => setOpen(!open)}
          className="flex min-h-[50px] min-w-0 flex-1 basis-56 items-center gap-3 rounded-xl py-2.5 pr-2 pl-4 text-left text-[13.5px] -outline-offset-2"
        >
          <Icon name="chevron" className={`size-[14px] text-faint transition-transform ${open ? 'rotate-90' : ''}`} />
          <Icon name={icon} className={`size-4 ${color}`} />
          <span className="min-w-0">
            <b className="font-medium">{title}</b>
            {summary !== undefined && (
              <>
                {' '}
                <span className="text-muted">— {summary}</span>
              </>
            )}
          </span>
        </button>
      </div>
      {open && (
        <div id={id} className="border-t border-line/70 motion-safe:animate-rise">
          {children}
        </div>
      )}
    </section>
  )
}

/** What a card says first: the state of something in a few words, behind a dot of its tone. */
export function Headline({ tone, children }: { tone: Tone; children: ReactNode }) {
  return (
    <p className="mt-4 flex items-center gap-3 text-[21px] leading-7 font-semibold tracking-[-0.022em]">
      <Dot tone={tone} />
      {children}
    </p>
  )
}

/** One line of a description list. */
export function Fact({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[112px_minmax(0,1fr)] gap-3 border-b border-line/70 px-4 py-3 text-[13px] last:border-b-0 lg:px-5">
      <dt className="text-faint">{name}</dt>
      <dd className="[overflow-wrap:anywhere]">{children}</dd>
    </div>
  )
}

/**
 * A URL or path. It wraps after a separator, such as a slash. Only a part that is
 * longer than the line is broken elsewhere.
 */
export function Address({ children }: { children: string }) {
  const parts = children.match(/[^/@]+[/@]*|[/@]+/g) ?? []
  return (
    <span className="font-mono text-xs">
      {parts.map((part, index) => (
        <Fragment key={index}>
          {index > 0 && <wbr />}
          {part}
        </Fragment>
      ))}
    </span>
  )
}

export function Notice({ tone, children }: { tone: 'ok' | 'warn' | 'fail'; children: ReactNode }) {
  const colors = { ok: 'border-emerald/28 bg-emerald/7', warn: 'border-amber/30 bg-amber/7', fail: 'border-red/30 bg-red/7' }[tone]
  return (
    <p role="status" className={`mb-4 rounded-xl border px-4 py-3 text-[13px] text-muted ${colors}`}>
      {children}
    </p>
  )
}

/** Explains why something failed, within the card or panel that it affects. */
export function ErrorLine({ children }: { children: ReactNode }) {
  return (
    <p role="alert" className="px-4 py-3 text-[13px] text-rose lg:px-5">
      {children}
    </p>
  )
}

/** Explains what a card needs, above its content. */
export function Message({ children }: { children: ReactNode }) {
  return <p className="border-b border-line/70 px-4 py-3 text-[13px] text-gold last:border-b-0 lg:px-5">{children}</p>
}

/** Placeholder for a list without entries. */
export function Empty({ children }: { children: ReactNode }) {
  return <p className="px-4 py-10 text-center text-[13px] text-faint">{children}</p>
}

export function Avatar({ name }: { name: string }) {
  return (
    <span
      aria-hidden="true"
      className="grid size-7 shrink-0 place-items-center rounded-full bg-emerald/12 text-[12px] font-semibold text-mint ring-1 ring-emerald/30 ring-inset"
    >
      {name.charAt(0).toUpperCase()}
    </span>
  )
}
