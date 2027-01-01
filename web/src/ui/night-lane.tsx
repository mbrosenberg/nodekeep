import type { ReactNode } from 'react'
import { ticksOf } from './level-scale'
import { Mark } from './mark'
import { useWidth } from './use-width'

export interface Night {
  /** In milliseconds. */
  at: number
  /** Whether somebody has looked that it works, and whether it did. */
  sign?: 'done' | 'wrong'
}

interface NightLaneProps {
  title: string
  /** What it shows, for people who cannot see it. */
  label: string
  nights: Night[]
  /** When it begins and ends, in milliseconds. It ends now. */
  from: number
  to: number
  /** The facts below it. */
  children?: ReactNode
}

/** How much space there is from the name of a day to the next one, in pixels. At the end is that of today. */
const dayStep = 130
const todayWidth = 72

/** What has been made in each of the last nights, one line each, with a sign above those that were tested. */
export function NightLane({ title, label, nights, from, to, children }: NightLaneProps) {
  const [watch, width = 0] = useWidth()
  const space = Number.isFinite(width) && width > 0 ? width : 1000
  const x = (at: number) => ((at - from) / (to - from)) * space
  return (
    <div className="@container">
      <figure aria-label={title} className="plate px-4 pt-4 @min-[640px]:px-8 @min-[640px]:pt-7">
        <figcaption className="type-small text-bone-3 font-medium">{title}</figcaption>
        <div ref={watch} role="img" aria-label={label} className="border-rule-2 relative mt-3 h-9 border-b">
          {nights.map(({ at, sign }) => (
            <span key={at} className="absolute bottom-0 flex -translate-x-1/2 flex-col items-center gap-1" style={{ left: x(at) }}>
              {sign && <Mark kind={sign} />}
              <span className={`h-3 w-0.5 ${sign === 'wrong' ? 'bg-red' : 'bg-bone-2'}`} />
            </span>
          ))}
          <span className="bg-ice absolute right-0 bottom-0 h-6 w-px" />
        </div>
        <div aria-hidden="true" className="type-small text-bone-3 relative h-7">
          {ticksOf(from, to, space, space > 640 ? dayStep : todayWidth)
            .filter(({ time }) => space - x(time) > todayWidth)
            .map(({ time, label }) => (
              <span key={time} className="absolute top-0 flex -translate-x-1/2 flex-col items-center" style={{ left: x(time) }}>
                <span className="bg-rule-2 h-1 w-px" />
                <span className="mt-1 whitespace-nowrap">{label}</span>
              </span>
            ))}
          <span className="text-ice absolute top-2 right-0">Today</span>
        </div>
        {children}
      </figure>
    </div>
  )
}
