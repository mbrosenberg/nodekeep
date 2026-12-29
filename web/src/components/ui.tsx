import { Fragment, type ComponentProps, type ReactNode } from 'react'
import { dotColors, usageTone, type Tone } from '../lib/tones'
import { Icon, type IconName } from './Icon'

export function Dot({ tone }: { tone: Tone }) {
  return <span aria-hidden="true" data-tone={tone} className={`inline-block size-[7px] shrink-0 rounded-full ${dotColors[tone]}`} />
}

const pillColors: Record<Tone, string> = {
  ok: 'border-mint/28 bg-emerald/12 text-mint',
  info: 'border-sky/30 bg-sky/12 text-sky',
  warn: 'border-amber/30 bg-amber/10 text-amber',
  fail: 'border-rose/32 bg-rose/12 text-rose',
  muted: 'border-muted/20 bg-muted/9 text-muted',
}

export function Pill({ tone, children }: { tone: Tone; children: ReactNode }) {
  return (
    <span className={`inline-flex h-[22px] items-center gap-1.5 rounded-full border px-2.5 text-[11.5px] leading-none font-semibold whitespace-nowrap ${pillColors[tone]}`}>
      <span aria-hidden="true" className="size-1.5 rounded-full bg-current" />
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

const barColors: Record<Tone, string> = { ok: 'bg-emerald', info: 'bg-sky', warn: 'bg-amber', fail: 'bg-rose', muted: 'bg-faint' }

const buttonColors = {
  primary: 'bg-emerald font-semibold text-[#03130d] hover:bg-mint disabled:bg-emerald/35',
  danger: 'border border-rose/40 bg-rose/14 font-semibold text-rose hover:bg-rose/22 disabled:opacity-50',
  secondary: 'border border-line-strong bg-raised font-medium text-ink hover:border-mint/45 disabled:text-faint disabled:hover:border-line-strong',
}

/** A button that starts an action. It is larger on touchscreens, like all controls. */
export function Button({ kind = 'secondary', icon, children, ...props }: { kind?: keyof typeof buttonColors; icon?: IconName } & ComponentProps<'button'>) {
  return (
    <button type="button" {...props} className={`inline-flex h-8 touch-target shrink-0 items-center justify-center gap-1.5 rounded-lg px-3 text-[12.5px] whitespace-nowrap ${buttonColors[kind]}`}>
      {icon && <Icon name={icon} className="size-[15px]" />}
      {children}
    </button>
  )
}

/** The class of a button that consists of an icon only. */
export const iconButton = 'grid size-[30px] touch-target min-w-[40px] shrink-0 place-items-center rounded-lg border lg:min-w-0'

/** The class of a link on a line of its own. */
export const textLink = 'touch-target inline-flex items-center font-semibold text-mint hover:underline'

/**
 * A choice between a few filters, with the number of matches for each. On small
 * screens, they stay on one line that scrolls.
 */
export function FilterButtons<T extends string>({ options, value, onChange }: { options: { value: T; label: string; count: number; tone?: Tone }[]; value: T; onChange: (value: T) => void }) {
  return (
    // The padding leaves room for the outline of the focus, which would be cut off.
    <div className="-m-1 flex max-w-[calc(100%+8px)] flex-nowrap gap-1.5 overflow-x-auto overscroll-x-contain p-1 [scrollbar-width:none] lg:flex-wrap lg:overflow-visible">
      {options.map((option) => (
        <button
          key={option.value}
          type="button"
          aria-pressed={option.value === value}
          onClick={() => onChange(option.value)}
          className={`inline-flex h-[26px] touch-target shrink-0 items-center gap-1.5 rounded-lg border px-2.5 text-xs font-medium whitespace-nowrap ${
            option.value === value ? 'border-line-strong bg-raised text-ink' : 'border-line text-muted hover:text-ink'
          }`}
        >
          {option.tone && <Dot tone={option.tone} />}
          {option.label} {option.count}
        </button>
      ))}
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
      className={`h-[28px] touch-target max-w-full min-w-0 rounded-lg border bg-surface px-2 text-xs font-medium lg:max-w-[240px] ${value ? 'border-mint/45 text-ink' : 'border-line-strong text-muted'}`}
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

/** Shows how much of a resource is used. */
export function Bar({ percent, label }: { percent: number; label: string }) {
  return (
    <div
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(percent)}
      className="h-1.5 overflow-hidden rounded-full bg-muted/14"
    >
      <div className={`h-full rounded-full ${barColors[usageTone(percent)]}`} style={{ width: `${percent}%` }} />
    </div>
  )
}

export function Card({ title, note, actions, children }: { title: string; note?: ReactNode; actions?: ReactNode; children: ReactNode }) {
  return (
    <section aria-label={title} className="min-w-0 rounded-[14px] border border-line bg-surface">
      <header className="flex min-h-[50px] flex-wrap items-center gap-x-2.5 gap-y-2 border-b border-line px-4 py-2.5">
        <h2 className="text-[13.5px] font-semibold whitespace-nowrap">{title}</h2>
        {note && <span className="text-xs text-faint">{note}</span>}
        {actions && <div className="ml-auto flex max-w-full min-w-0 flex-wrap items-center gap-1.5">{actions}</div>}
      </header>
      {children}
    </section>
  )
}

/** One line of a description list. */
export function Fact({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[104px_minmax(0,1fr)] gap-3 border-b border-line px-4 py-2.5 text-[13px] last:border-b-0">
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
  const colors = { ok: 'border-mint/28 bg-emerald/7', warn: 'border-amber/30 bg-amber/7', fail: 'border-rose/30 bg-rose/7' }[tone]
  return (
    <p role="status" className={`mb-4 rounded-xl border px-4 py-3 text-[13px] text-muted ${colors}`}>
      {children}
    </p>
  )
}

/** Explains why something failed, within the card or panel that it affects. */
export function ErrorLine({ children }: { children: ReactNode }) {
  return (
    <p role="alert" className="px-4 py-3 text-[13px] text-rose">
      {children}
    </p>
  )
}

/** Explains what a card needs, above its content. */
export function Message({ children }: { children: ReactNode }) {
  return <p className="border-b border-line px-4 py-3 text-[13px] text-amber last:border-b-0">{children}</p>
}

/** Placeholder for a list without entries. */
export function Empty({ children }: { children: ReactNode }) {
  return <p className="px-4 py-8 text-center text-[13px] text-faint">{children}</p>
}

export function Avatar({ name }: { name: string }) {
  return (
    <span
      aria-hidden="true"
      className="grid size-[30px] shrink-0 place-items-center rounded-full bg-linear-135 from-[#6ee7b7] to-emerald text-[12.5px] font-bold text-[#03130d]"
    >
      {name.charAt(0).toUpperCase()}
    </span>
  )
}
