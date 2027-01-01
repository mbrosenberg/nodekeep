import type { ReactNode } from 'react'
import { Mark } from './mark'
import type { NodeTime } from './node-time'
import { ticksIn } from './time-ticks'

export interface TimeMark {
  /** In milliseconds. */
  at: number
  kind: 'ran' | 'failed' | 'planned'
}

interface Span {
  from: number
  to: number
}

const hour = 3_600_000
const placeIn = ({ from, to }: Span, at: number) => `${(((at - from) / (to - from)) * 100).toFixed(2)}%`

interface TimeHeadProps extends Span {
  now: number
  time: NodeTime
}

/** The hours above some lanes, with now among them. */
export function TimeHead({ from, to, now, time }: TimeHeadProps) {
  const isNear = (at: number, other: number) => Math.abs(at - other) < 1.8 * hour
  return (
    <span aria-hidden="true" className="relative -mb-[7px] block h-[50px]">
      <span className="text-ice absolute top-0.5 -translate-x-1/2" style={{ left: placeIn({ from, to }, now) }}>
        now
      </span>
      <span className="bg-ice absolute top-5 bottom-0 w-px" style={{ left: placeIn({ from, to }, now) }} />
      {ticksIn(from, to, 6, time).map(({ at, text }) => (
        <span key={at} className="absolute bottom-0 flex -translate-x-1/2 flex-col items-center" style={{ left: placeIn({ from, to }, at) }}>
          {![from, now, to].some((other) => isNear(at, other)) && <span className="mb-[3px]">{text}</span>}
          <span className="bg-edge h-1 w-px" />
        </span>
      ))}
    </span>
  )
}

const looks = { ran: 'bg-bone-2 h-3', failed: '', planned: 'bg-bone-4 h-1.5' }

function Marks({ marks, span, time }: { marks: TimeMark[]; span: Span; time: NodeTime }) {
  return marks.map(({ at, kind }, index) => (
    // The mark itself is so narrow that nobody could point at it.
    <span key={index} title={`${kind === 'failed' ? 'Failed ' : kind === 'planned' ? 'Starts ' : ''}${time.day(at)} ${time.clock(at)}`.replace(/^./, (letter) => letter.toUpperCase())} className="absolute top-0 flex h-full w-2 -translate-x-1/2 items-center justify-center" style={{ left: placeIn(span, at) }}>
      {kind === 'failed' ? <Mark kind="wrong" /> : <span className={`w-0.5 ${looks[kind]}`} />}
    </span>
  ))
}

interface TimeLaneProps extends Span {
  now: number
  time: NodeTime
  marks: TimeMark[]
  /** All that it shows, for people who cannot see it. */
  label: string
  running?: boolean
  /** Stands at its end, for what comes later. */
  end?: ReactNode
}

/** When something has run, and when it does again. What failed lies above all else. */
export function TimeLane({ from, to, now, time, marks, label, running, end }: TimeLaneProps) {
  return (
    <span role="img" aria-label={label} className="relative flex h-5 items-center gap-2.5">
      <span className="bg-rule-1 h-px flex-1" />
      {end && <span className="type-small text-bone-3">{end}</span>}
      <Marks marks={marks.toSorted((a, b) => Number(a.kind === 'failed') - Number(b.kind === 'failed'))} span={{ from, to }} time={time} />
      {running && (
        <span className="bg-ground-1 absolute z-[6] -translate-x-1/2 rounded-full p-0.5" style={{ left: placeIn({ from, to }, now) }}>
          <Mark kind="running" turning />
        </span>
      )}
    </span>
  )
}

/** When something starts from now on. */
export function TimeAhead({ from, to, time, starts, label }: Span & { time: NodeTime; starts: number[]; label: string }) {
  return (
    <div role="img" aria-label={label} className="type-small text-bone-3 pt-1">
      <div className="border-rule-1 relative h-5 border-b">
        <span className="bg-ice absolute top-0 -bottom-1 left-0 w-px" />
        {starts.map((at) => (
          <span key={at} className="bg-bone-2 absolute bottom-0 h-1.5 w-0.5 -translate-x-1/2" style={{ left: placeIn({ from, to }, at) }} />
        ))}
      </div>
      <div className="relative h-6">
        <span className="text-ice absolute top-2 left-0">now</span>
        {ticksIn(from, to, 12, time).map(({ at, text }) => (
          <span key={at} className="absolute top-0 flex -translate-x-1/2 flex-col items-center" style={{ left: placeIn({ from, to }, at) }}>
            <span className="bg-edge h-1 w-px" />
            {at - from > 4 * hour && to - at > 1.5 * hour && <span className="mt-1">{text}</span>}
          </span>
        ))}
      </div>
    </div>
  )
}
