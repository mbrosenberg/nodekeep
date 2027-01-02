import { Link, type LinkProps } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import type { About } from '../runs'
import { Slot } from './action'
import { Icon } from './icons'
import { Mark, type MarkKind } from './mark'
import { RowContext } from './row-context'

/** What a mark says to people who cannot see it. */
const says: Partial<Record<MarkKind, string>> = { good: 'Good', better: 'Something better is there', look: 'Have a look', wrong: 'Something is wrong', running: 'Something is running' }

/** Lines that each say something about one subject. */
export function Ledger({ label, children }: { label: string; children: ReactNode }) {
  return (
    <RowContext value>
      <ul aria-label={label} data-rows className="@container">
        {children}
      </ul>
    </RowContext>
  )
}

interface LedgerLineProps {
  mark: MarkKind
  title: string
  /** Where the name leads, if there is more to see than the line says. */
  link?: LinkProps
  /** The one button or link that ends what the sentence says. */
  action?: ReactNode
  /** What the line is about. While a run changes that, its button is not there. */
  about?: About
  meter?: ReactNode
  /** One sentence or two. */
  children: ReactNode
}

export function LedgerLine({ mark, title, link, action, about, meter, children }: LedgerLineProps) {
  return (
    <li className="group/line border-rule-1 type-sentence relative grid grid-cols-[8px_1fr] items-start gap-x-4 border-b pt-4 pb-[15px] last:border-none @min-[600px]:grid-cols-[8px_96px_minmax(0,1fr)_auto]">
      <Mark kind={mark} className="mt-1.5 max-md:mt-[7px]" />
      <h3 className="type-heading contents">
        {/* On a narrow page, the name takes the whole line. */}
        {link ? (
          <Link {...link} className="group/name target flex items-center justify-between font-semibold @min-[600px]:hover:underline @min-[600px]:hover:underline-offset-[3px]">
            {says[mark] && <span className="sr-only">{says[mark]}: </span>}
            {title}
            <Icon name="chevron" size={12} className="text-bone-3 group-hover/name:text-bone-1 ml-auto @min-[600px]:hidden" />
          </Link>
        ) : (
          <span className="font-semibold">{title}</span>
        )}
      </h3>
      <div className="col-start-2 min-w-0 @max-[600px]:mt-0.5 @min-[600px]:col-start-3 @min-[600px]:-ml-1">
        <p className="text-bone-2 break-words @min-[600px]:text-balance">{children}</p>
        {meter}
      </div>
      <Slot about={about} className="col-start-2 empty:hidden @max-[600px]:mt-3 @min-[600px]:col-start-4 @min-[600px]:-my-1 @min-[600px]:ml-2">
        {action}
      </Slot>
    </li>
  )
}

/** The color of a state, for a number or a meter. */
export type Ink = 'yellow' | 'orange' | 'red'
const inks: Record<Ink, string> = { yellow: 'bg-yellow', orange: 'bg-orange', red: 'bg-red' }

/**
 * How much of something there is, and how much stays after the action of the line. The part that goes away is
 * dimmed while the pointer or the keyboard is at the button.
 */
export function LevelMeter({ label, value, after = value, ink }: { label: string; value: number; after?: number; ink: Ink }) {
  const percent = (part: number) => Math.min(100, Math.max(0, part * 100))
  const [now, then] = [percent(value), percent(after)]
  const hasMore = then < now
  return (
    <div role="meter" aria-label={label} aria-valuenow={Math.round(now)} aria-valuemin={0} aria-valuemax={100} aria-valuetext={`${Math.round(now)} %${hasMore ? `, and ${Math.round(then)} % afterwards` : ''}`} className="bg-ground-3 relative mt-3 mb-1 h-1.5 w-full rounded-xs @min-[600px]:max-w-60">
      <span
        className={`absolute inset-y-0 left-0 rounded-xs transition-[width,opacity] duration-600 group-has-[button:hover]/line:opacity-35 group-has-[button:focus-visible]/line:opacity-35 group-has-[button:hover]/line:duration-160 ${inks[ink]}`}
        style={{ width: `${now}%` }}
      />
      {hasMore && (
        <>
          <span className="bg-ash absolute inset-y-0 left-0 rounded-l-xs transition-[width] duration-600" style={{ width: `${then}%` }} />
          <span className="bg-bone-1 absolute -inset-y-[3px] w-0.5 -translate-x-1/2 transition-[left] duration-600" style={{ left: `${then}%` }} />
        </>
      )}
    </div>
  )
}
