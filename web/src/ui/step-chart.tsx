import { type PointerEvent, useState } from 'react'
import { placeLabels, widthOfText } from './place-labels'
import { useWidth } from './use-width'

export interface Step {
  /** Since when it has the value, in milliseconds. */
  at: number
  value: number
  /** What has happened then, if that says why the value is another one. */
  event?: {
    /** What it begins with, if that is the name of something for a machine. */
    code?: string
    text: string
  }
  /** The day, for the axis. */
  day: string
  /** All about it, for whoever points at it. */
  detail: string
}

interface StepChartProps {
  label: string
  steps: Step[]
  /** When it begins and ends, in milliseconds. */
  from: number
  to: number
  top: number
  /** Values with a line. The first one is the ground. */
  lines: number[]
  /** The classes of the color of the last value. */
  last: { text: string; bg: string }
}

const height = 200
const row = 18
const gutter = 36
/** How wide a letter of a code is. All have the same width. */
const codeLetter = 7.3

/** A value that stays the same until something happens, with what that was above it. */
export function StepChart({ label, steps, from, to, top, lines, last }: StepChartProps) {
  const [box, width = 0] = useWidth()
  const [picked, setPicked] = useState<number>()
  const end = steps.at(-1)
  const x = (at: number) => (Math.max(0, at - from) / (to - from)) * width
  const y = (value: number) => height - (value / top) * height
  const events = steps.flatMap((step) => (step.event ? [{ ...step, event: step.event }] : []))
  const places = placeLabels(events.map(({ at, event }) => ({ from: x(at), to: x(at), width: widthOfText(event.text) + (event.code?.length ?? 0) * codeLetter })), width)
  const levels = Math.max(0, ...places.map((place) => (place ? place.level + 1 : 0)))
  const above = levels * row + 8
  const path = steps.map(({ at, value }, index) => (index === 0 ? `M0 ${y(value)}` : `H${x(at)}V${y(value)}`)).join('') + `H${width}`
  // The beginning and the end always have a name, and what happened if that has space between them.
  const first = steps[0]
  const days = [
    ...(first ? [{ at: 0, text: first.day, side: 'left' as const }] : []),
    ...events.flatMap(({ at, day }, index) => (places[index] ? [{ at: x(at), text: day, side: 'middle' as const }] : [])),
  ]
  const shownDays = days.reduceRight<typeof days>((shown, day) => {
    const half = widthOfText(day.text) / 2
    const limit = (shown[0]?.at ?? width) - widthOfText(shown[0]?.text ?? 'Today') / (shown[0] ? 2 : 1) - 12
    const fits = day.side === 'left' ? half * 2 < limit : day.at + half < limit && day.at - half > widthOfText(first?.day ?? '') + 12
    return fits ? [day, ...shown] : shown
  }, [])
  const pick = (event: PointerEvent<HTMLDivElement>) => {
    const at = event.clientX - event.currentTarget.getBoundingClientRect().left
    setPicked(Math.max(0, steps.findLastIndex((step) => x(step.at) <= at)))
  }
  const shown = picked === undefined ? undefined : steps[picked]
  const middle = shown && picked !== undefined ? (x(shown.at) + x(steps[picked + 1]?.at ?? to)) / 2 : 0
  return (
    <figure role="img" aria-label={label} className="pt-1" style={{ paddingLeft: gutter, paddingRight: gutter }}>
      <div ref={box} className="relative" style={{ paddingTop: above }} onPointerMove={pick} onPointerLeave={() => setPicked(undefined)}>
        {events.map(({ at, value, event }, index) => {
          const place = places[index]
          if (!place) return null
          const top = (levels - place.level - 1) * row
          return (
            <span key={at}>
              <span className="type-small text-bone-2 absolute whitespace-nowrap" style={place.line === place.left ? { top, left: place.left } : { top, right: width - place.right }}>
                {event.code && <span className="type-mono-small">{event.code}</span>}
                {event.text}
              </span>
              <span className="bg-edge absolute w-px" style={{ left: place.line - 0.5, top: top + 17, height: above + y(Math.max(value, steps[steps.findIndex((step) => step.at === at) - 1]?.value ?? 0)) - top - 21 }} />
            </span>
          )
        })}
        <div className="relative" style={{ height }}>
          {lines.map((value, index) => (
            <span key={value} className={`absolute inset-x-0 h-px ${index === 0 ? 'bg-edge' : 'bg-rule-1'}`} style={{ top: y(value) - (index === 0 ? 1 : 0.5) }}>
              <span className="type-small text-bone-3 absolute right-full -top-2 mr-2">{value}</span>
            </span>
          ))}
          <svg aria-hidden="true" width={width} height={height} className="absolute inset-0 overflow-visible">
            <path d={`${path}V${height}H0Z`} className="fill-bone-2/8" />
            <path d={path} fill="none" strokeWidth="1.5" className="stroke-bone-2" />
          </svg>
          {end && (
            <span className="absolute left-full" style={{ top: y(end.value) }}>
              <span className={`absolute size-[5px] -translate-1/2 ${last.bg}`} />
              <span className={`type-small absolute -top-2 left-2 font-semibold ${last.text}`}>{end.value}</span>
            </span>
          )}
          {shown && (
            <span className="raised type-small pointer-events-none absolute z-10 w-max -translate-x-1/2 px-2.5 py-1.5" style={{ left: Math.min(Math.max(middle, 70), width - 70), top: Math.max(0, y(shown.value) - 38) }}>
              {shown.detail}
            </span>
          )}
        </div>
        <div className="type-small text-bone-3 relative h-7">
          {[...shownDays, { at: width, text: 'Today', side: 'right' as const }].map(({ at, text, side }) => (
            <span key={text} className="absolute top-0" style={{ left: at }}>
              <span className="bg-edge block h-1 w-px" />
              <span className={`absolute top-2 whitespace-nowrap ${side === 'left' ? 'left-0' : side === 'right' ? 'right-0' : '-translate-x-1/2'}`}>{text}</span>
            </span>
          ))}
        </div>
      </div>
    </figure>
  )
}
