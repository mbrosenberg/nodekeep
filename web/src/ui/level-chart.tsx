import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { type PointerEvent, type ReactNode, useMemo, useState } from 'react'
import { type At, calm, pieces, placesOf, smooth, valueAt } from './day-layout'
import { when } from './format'
import { ticksOf } from './level-scale'
import { useWidth } from './use-width'

/** Something that has happened, with a line from its label down to the curve. */
export interface LevelEvent {
  key: string
  /** In milliseconds. */
  time: number
  label: string
  /** It still goes on. */
  isLive?: boolean
}

interface LevelChartProps {
  title: string
  points: readonly At[]
  /** Writes a value with its unit. */
  format: (value: number) => string
  /** What the value is a part of, such as "of one core". */
  unit?: string
  /** The values at the left, from the lowest one to that at the top. */
  scale: readonly { value: number; label: string }[]
  /** The value that it cannot exceed, or above which something happens, and what that is. */
  limit?: { value: number; label: string }
  events?: readonly LevelEvent[]
  /** When it begins and ends, in milliseconds. It ends now. */
  from: number
  to: number
}

const minute = 60_000
/** The title and the number. */
const heading = 56
const row = 18
/** How many rows of labels there can be. */
const rows = 2
/** What a letter needs in a label, in pixels. */
const letter = 6.1
/** How old the last value can be to be that of now. */
const recent = 5 * minute

/** The ground for the two or three charts of a section, which stand next to each other if there is space. */
export function LevelCharts({ children }: { children: ReactNode }) {
  return (
    <div className="@container">
      <div className="plate grid gap-x-12 gap-y-8 p-4 @min-[640px]:grid-cols-2 @min-[640px]:p-8 @min-[640px]:[&>:nth-child(3)]:col-span-2 @min-[900px]:has-[>:nth-child(3)]:grid-cols-3 @min-[900px]:[&>:nth-child(3)]:col-span-1">{children}</div>
    </div>
  )
}

/** How much of something is in use over a time, and what has happened meanwhile. */
export function LevelChart({ title, points, format, unit, scale, limit, events = [], from, to }: LevelChartProps) {
  const [watch, width = 0] = useWidth()
  const [picked, setPicked] = useState<number>()
  const isMeasurable = Number.isFinite(width) && width > 0
  const space = isMeasurable ? width : 1000
  const highest = scale.at(-1)?.value ?? 1
  const x = (time: number) => ((Math.min(to, Math.max(from, time)) - from) / (to - from)) * space
  const lowest = scale[0]?.value ?? 0
  const y = (value: number) => 1 - Math.min(1, Math.max(0, (value - lowest) / (highest - lowest)))
  const curve = useMemo(() => {
    const measured = points.filter(([time]) => time >= from && time <= to)
    const gaps = measured.slice(1).map(([time], index) => time - (measured[index]?.[0] ?? time)).sort((a, b) => a - b)
    // Most values come after the same time, and a missing one or two are no gap.
    const usual = gaps[Math.floor(gaps.length / 2)] ?? minute
    // A mean for every two pixels, and the last value as it is.
    const interval = ((to - from) / space) * 2
    return pieces([...calm(measured.slice(0, -1), interval), ...measured.slice(-1)], Math.max(usual, interval) * 4)
  }, [points, from, to, space])
  // A run can have begun after the last look at the values.
  const shown = useMemo(() => events.filter(({ time }) => time >= from).map((event) => ({ ...event, time: Math.min(event.time, to) })), [events, from, to])
  const places = useMemo(() => placesOf(shown.map(({ key, time, label, isLive }) => ({ key, time, width: label.length * letter, rank: isLive ? 0 : 1 })), { from, to, width: space, rows, taken: 0 }), [shown, from, to, space])
  const last = points.at(-1)
  const isNow = last !== undefined && to - last[0] < recent
  const value = picked === undefined ? last?.[1] : valueAt(curve, picked)
  const time = picked ?? (isNow ? undefined : last?.[0])
  const all = points.map(([, value]) => value)
  const pick = (event: PointerEvent<HTMLElement>) => {
    const box = event.currentTarget.getBoundingClientRect()
    setPicked(from + ((event.clientX - box.left) / box.width) * (to - from))
  }
  return (
    <figure aria-label={title} className="min-w-0">
      <figcaption style={{ height: heading }}>
        <span className="type-small text-bone-3 block font-medium">{title}</span>
        <span className="mt-1 flex items-baseline gap-2.5 whitespace-nowrap">
          <span className="type-figure-medium">{value === undefined ? '–' : format(value)}</span>
          <span className="type-small text-bone-3">{[unit, time === undefined ? 'now' : when(timestampFromMs(time))].filter(Boolean).join(', ')}</span>
        </span>
      </figcaption>
      <div className="ml-9" style={{ paddingTop: rows * row }}>
        <div ref={watch} className="relative h-30 @min-[640px]:h-40">
          {scale.map(({ value, label }, index) => (
            <span key={value} aria-hidden="true" className={`absolute inset-x-0 border-t ${index === 0 ? 'border-edge' : value === limit?.value ? 'border-transparent' : 'border-rule-1'}`} style={{ top: `${y(value) * 100}%` }}>
              <span className="type-small text-bone-3 absolute right-full mr-2 -translate-y-1/2 whitespace-nowrap">{label}</span>
            </span>
          ))}
          {limit && (
            <span aria-hidden="true" className="border-edge absolute inset-x-0 border-t border-dashed" style={{ top: `${y(limit.value) * 100}%` }}>
              <span className="type-small text-bone-3 absolute top-1 left-1.5">{limit.label}</span>
            </span>
          )}
          <svg role="img" aria-label={last ? `${title}: ${isNow ? 'now' : when(timestampFromMs(last[0]))} ${format(last[1])}, highest ${format(Math.max(...all))}` : title} viewBox={`0 0 ${space} 100`} preserveAspectRatio="none" className="absolute inset-0 size-full overflow-visible">
            {curve.map((piece) => {
              const line = piece.map(([time, value]) => [x(time), y(value) * 100] as const)
              const [first, end] = [line[0]?.[0] ?? 0, line.at(-1)?.[0] ?? 0]
              return (
                <g key={first}>
                  <path d={`${smooth(line)}L${end} 100L${first} 100Z`} className="fill-bone-2/8" />
                  <path d={smooth(line)} fill="none" className="stroke-bone-2" strokeWidth="1.5" strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />
                </g>
              )
            })}
          </svg>
          {curve.length === 0 && <span className="type-small text-bone-3 absolute bottom-3 left-3">Nodekeep has just begun to measure.</span>}
          <div aria-hidden="true" onPointerMove={pick} onPointerLeave={() => setPicked(undefined)} className="absolute inset-0 touch-pan-y">
            {picked !== undefined && <span className="bg-edge absolute inset-y-0 w-px" style={{ left: x(picked) }} />}
          </div>
          {isMeasurable &&
            shown.map((event) => {
              const place = places.get(event.key)
              const top = place ? -(place.row + 1) * row : 0
              return (
                <span key={event.key} className={`type-small pointer-events-none absolute whitespace-nowrap ${event.isLive ? 'text-ice' : 'text-bone-2'}`} style={{ left: x(event.time), top, bottom: `${(1 - y(valueAt(curve, event.time) ?? 0)) * 100}%` }}>
                  <span aria-hidden="true" className={`absolute left-0 w-px ${event.isLive ? 'bg-ice' : 'bg-edge'} ${place ? 'top-[17px] bottom-0' : 'inset-y-0'}`} />
                  <span className={place ? `absolute top-0 ${place.side === 'left' ? 'right-0' : 'left-0'}` : 'sr-only'}>{event.label}</span>
                </span>
              )
            })}
          {last && <span aria-hidden="true" className={`pointer-events-none absolute size-[5px] -translate-1/2 ${isNow ? 'bg-ice' : 'bg-bone-2'}`} style={{ left: x(last[0]), top: `${y(last[1]) * 100}%` }} />}
        </div>
        <div aria-hidden="true" className="relative h-6">
          {ticksOf(from, to, space).map(({ time, label }) => (
            <span key={time} className="absolute top-0 flex -translate-x-1/2 flex-col items-center gap-1" style={{ left: x(time) }}>
              <span className="bg-edge h-1 w-px" />
              <span className="type-small text-bone-3 whitespace-nowrap">{label}</span>
            </span>
          ))}
        </div>
      </div>
    </figure>
  )
}
