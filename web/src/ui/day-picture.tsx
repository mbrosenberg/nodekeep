import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { Link, type LinkProps } from '@tanstack/react-router'
import { type PointerEvent, type ReactNode, useMemo, useState } from 'react'
import { type At, calm, hoursOf, pieces, placesOf, smooth, valueAt } from './day-layout'
import { clock } from './format'
import { Mark } from './mark'
import { useWidth } from './use-width'

/** Something that has happened, with a line from its label down to the curve. */
export interface DayEvent {
  key: string
  /** In milliseconds. */
  time: number
  mark?: 'wrong' | 'running'
  /** In a few words, with its time. */
  label: string
  /** Who gets a label first if there is no space for all of them: the lower, the earlier. */
  rank: number
  /** Explains it. */
  text: string
  link: LinkProps
}

interface DayPictureProps {
  /** What the curve shows, such as "Load of pi5". */
  title: string
  /** What the number at the curve is a part of, such as "of 4 cores". */
  unit: string
  /** In per cent. */
  points: readonly At[]
  /** The newest first. */
  events: readonly DayEvent[]
  /** The end, in milliseconds. */
  now: number
}

const day = 86_400_000
const minute = 60_000
const plot = 150
const row = 18
/** How many rows of labels there are, without the one of now. */
const rows = 4
const top = (rows + 1) * row + 8
/** The title and the number stand at the left of all rows but the lowest one. */
const taken = 180
/** How much space a letter needs in a label, in pixels. */
const letter = 6.1
/** How far a label stays away from the line of now. */
const clear = 6

/** What the scale goes up to, so that a quiet day is more than a line at its foot. */
const ceilingOf = (highest: number) => [20, 50].find((value) => value >= highest * 1.1) ?? 100

const Plain = ({ className = '', children }: { className?: string; children: ReactNode }) => <span className={`type-small absolute whitespace-nowrap ${className}`}>{children}</span>

/** The last 24 hours: one curve, and what has happened at the same time. */
export function DayPicture({ title, unit, points, events, now }: DayPictureProps) {
  const [watch, width = 0] = useWidth()
  const [picked, setPicked] = useState<number>()
  const from = now - day
  const isMeasurable = Number.isFinite(width) && width > 0
  const space = isMeasurable ? width : 1000
  const x = (time: number) => ((Math.min(now, Math.max(from, time)) - from) / day) * space
  const shown = useMemo(() => events.filter(({ time }) => time >= from), [events, from])
  const places = useMemo(
    () => placesOf(shown.map(({ key, time, label, rank, mark }) => ({ key, time, rank, width: label.length * letter + (mark ? 14 : 0) })), { from, to: now, width: space, rows, taken }),
    [shown, from, now, space],
  )
  const curve = useMemo(() => {
    const measured = points.filter(([time]) => time >= from && time <= now)
    // It ends at the value of now, and not at a mean.
    return pieces([...calm(measured.slice(0, -1), 10 * minute), ...measured.slice(-1)], 45 * minute)
  }, [points, from, now])
  const highest = ceilingOf(Math.max(0, ...curve.flatMap((piece) => piece.map(([, value]) => value))))
  const y = (value: number) => (1 - value / highest) * plot
  const last = points.at(-1)
  const isLive = last !== undefined && now - last[0] < 5 * minute
  const value = picked === undefined ? (isLive ? last[1] : undefined) : valueAt(curve, picked)
  const percent = (number: number) => `${Math.round(number)} %`
  const pick = (event: PointerEvent<HTMLElement>) => {
    const box = event.currentTarget.getBoundingClientRect()
    setPicked(from + ((event.clientX - box.left) / box.width) * day)
  }
  return (
    <figure aria-label={title} className="plate relative p-8">
      <figcaption className="relative">
        <span className="type-small text-bone-3 absolute top-0 left-0 font-medium">{title}</span>
        <span className="absolute top-5 left-0 flex items-baseline gap-2 whitespace-nowrap">
          <span className="type-figure-medium">{value === undefined ? '–' : percent(value)}</span>
          <span className="type-small text-bone-3">
            {unit}, {picked === undefined ? 'now' : clock(timestampFromMs(picked))}
          </span>
        </span>
      </figcaption>
      <div className="relative ml-9" style={{ height: top + plot + 24 }}>
        <div ref={watch} className="absolute inset-x-0 top-0" style={{ height: top + plot }}>
          {[1, 0.5, 0].map((part) => (
            <span key={part} aria-hidden="true" className={`absolute inset-x-0 h-px ${part === 0 ? 'bg-edge' : 'bg-rule-1'}`} style={{ top: top + y(highest * part) }}>
              <Plain className="text-bone-3 right-full mr-2 -translate-y-1/2">{highest * part}</Plain>
            </span>
          ))}
          <svg role="img" aria-label={`${title} in the last 24 hours${last ? `: ${isLive ? 'now' : 'at last'} ${percent(last[1])}, highest ${percent(Math.max(...points.map(([, value]) => value)))}` : ''}`} width={space} height={plot} viewBox={`0 0 ${space} ${plot}`} className="absolute left-0 overflow-visible" style={{ top }}>
            {curve.map((piece) => {
              const line = piece.map(([time, value]) => [x(time), y(value)] as const)
              const [first, end] = [line[0]?.[0] ?? 0, line.at(-1)?.[0] ?? 0]
              return (
                <g key={first}>
                  <path d={`${smooth(line)}L${end} ${plot}L${first} ${plot}Z`} className="fill-bone-2/8" />
                  <path d={smooth(line)} fill="none" className="stroke-bone-2" strokeWidth="1.5" strokeLinejoin="round" strokeLinecap="round" />
                </g>
              )
            })}
          </svg>
          {curve.length === 0 && <Plain className="text-bone-3 bottom-4 left-4">Nodekeep has just begun to measure.</Plain>}
          <div aria-hidden="true" onPointerMove={pick} onPointerLeave={() => setPicked(undefined)} className="absolute inset-x-0" style={{ top, height: plot }}>
            {picked !== undefined && <span className="bg-edge absolute inset-y-0 w-px" style={{ left: x(picked) }} />}
          </div>
          {isMeasurable && shown.toReversed().map((event) => <Event key={event.key} event={event} x={x(event.time)} place={places.get(event.key)} foot={top + y(valueAt(curve, event.time) ?? 0)} space={space} />)}
          <span aria-hidden="true" className="bg-ice pointer-events-none absolute right-0 w-px" style={{ top: 17, height: top + y(isLive ? last[1] : 0) - 17 }} />
          <Plain className="text-ice top-0 right-0">now {clock(timestampFromMs(now))}</Plain>
          {isLive && <span aria-hidden="true" className="bg-ice pointer-events-none absolute -right-0.5 size-[5px] -translate-y-1/2" style={{ top: top + y(last[1]) }} />}
        </div>
        <div aria-hidden="true" className="absolute inset-x-0 bottom-0 h-6">
          {hoursOf(from, now).map((time) => (
            <span key={time} className="absolute top-0 flex -translate-x-1/2 flex-col items-center gap-1" style={{ left: `${((time - from) / day) * 100}%` }}>
              <span className="bg-edge h-1 w-px" />
              <span className="type-small text-bone-3">{clock(timestampFromMs(time))}</span>
            </span>
          ))}
        </div>
      </div>
    </figure>
  )
}

interface EventProps {
  event: DayEvent
  x: number
  /** Missing if there is no space for its label. */
  place: ReturnType<ReturnType<typeof placesOf>['get']>
  /** Where its line ends, from the top. */
  foot: number
  /** How wide all of it is. */
  space: number
}

function Event({ event: { mark, label, text, link }, x, place, foot, space }: EventProps) {
  const isRunning = mark === 'running'
  const line = `pointer-events-none absolute w-px ${isRunning ? 'bg-ice' : 'bg-edge group-hover:bg-bone-1 group-focus-visible:bg-bone-1'}`
  const hint = (
    <span className={`type-small bg-ground-2 border-rule-2 text-bone-1 pointer-events-none absolute top-full z-10 mt-1.5 hidden w-max max-w-80 whitespace-normal rounded-md border px-2 py-[5px] group-hover:block group-focus-visible:block ${x > space / 2 ? 'right-0' : 'left-0'}`}>
      {text}
    </span>
  )
  if (!place) {
    // A short line at the foot says that there was something, and explains it under the pointer.
    return (
      <Link {...link} aria-label={`${label}. ${text}`} className="group absolute h-4 w-2.5 hover:z-10 focus-visible:z-10 -translate-x-1/2" style={{ left: x, top: top + plot - 8 }}>
        <span className={`${line} left-1/2 h-2`} />
        {hint}
      </Link>
    )
  }
  const start = (rows - place.row) * row
  const isLeft = place.side === 'left'
  return (
    <Link {...link} className={`group type-small absolute flex h-4 hover:z-10 focus-visible:z-10 items-center gap-1.5 whitespace-nowrap ${mark ? 'text-bone-1' : 'text-bone-2'} hover:text-bone-1 ${isLeft ? '-translate-x-full' : ''}`} style={{ left: x, top: start, paddingRight: isLeft ? Math.max(0, clear - (space - x)) : 0 }}>
      {mark && <Mark kind={mark} />}
      {label}
      <span aria-hidden="true" className={`${line} top-[17px] ${isLeft ? 'right-0' : 'left-0'}`} style={{ height: Math.max(0, foot - start - 17) }} />
      {hint}
    </Link>
  )
}
