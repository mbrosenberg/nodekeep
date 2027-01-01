import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { timestampFromMs, timestampMs } from '@bufbuild/protobuf/wkt'
import { type ReactNode, useState } from 'react'
import { ceiling } from './format'

export interface Point {
  time: Timestamp
  value: number
}

const width = 600
const height = 160
const inset = { left: 4, right: 4, top: 14, bottom: 1 }

interface ChartProps {
  title: string
  points: Point[]
  format: (value: number) => string
  /** Drawn as a line that the values should not reach. */
  limit?: number
  /** Says when a value was measured. */
  at: (time: Timestamp) => string
  /** Says when the chart begins and ends. */
  ends?: (time: Timestamp) => string
  /** When the chart ends, in milliseconds. The last value can be older, and is not the one of now then. */
  until?: number
}

/** How old the value of now can be, in milliseconds. */
const recent = 5 * 60_000

/** The ground for the charts of a section, which stand next to each other. */
export function Charts({ children }: { children: ReactNode }) {
  return <div className="plate grid gap-x-12 gap-y-8 p-4 md:grid-cols-2 md:p-8">{children}</div>
}

/** The course of one value over time. */
export function Chart({ title, points, format, limit, at: timeOf, ends = timeOf, until = 0 }: ChartProps) {
  const [picked, setPicked] = useState<number>()
  const last = points.at(-1)
  if (points.length < 2 || !points[0] || !last) {
    return (
      <figure>
        <figcaption className="type-small text-bone-3 font-medium">{title}</figcaption>
        <p className="type-sentence text-bone-2 py-10">Nodekeep has just begun to measure.</p>
      </figure>
    )
  }
  const from = timestampMs(points[0].time)
  const to = Math.max(until, timestampMs(last.time))
  const span = Math.max(1, to - from)
  const newest = to - timestampMs(last.time) > recent ? timeOf(last.time) : 'now'
  const highest = Math.max(...points.map((point) => point.value))
  const top = limit && highest > limit / 3 ? limit * 1.1 : ceiling(highest * 1.1)
  const x = (point: Point) => inset.left + ((timestampMs(point.time) - from) / span) * (width - inset.left - inset.right)
  const y = (value: number) => inset.top + (1 - value / top) * (height - inset.top - inset.bottom)
  const line = points.map((point) => `${x(point).toFixed(1)},${y(point.value).toFixed(1)}`).join(' ')
  const point = (picked !== undefined && points[picked]) || last
  const pick = (event: React.PointerEvent<SVGSVGElement>) => {
    const bounds = event.currentTarget.getBoundingClientRect()
    const at = from + ((event.clientX - bounds.left) / bounds.width) * span
    let nearest = 0
    points.forEach((point, index) => {
      if (Math.abs(timestampMs(point.time) - at) < Math.abs(timestampMs(points[nearest]?.time ?? point.time) - at)) nearest = index
    })
    setPicked(nearest)
  }
  return (
    <figure className="min-w-0">
      <figcaption>
        <span className="type-small text-bone-3 block font-medium">{title}</span>
        <span className="mt-1 flex items-baseline gap-2.5">
          <span className="type-figure-medium whitespace-nowrap">{format(point.value)}</span>
          <span className="type-small text-bone-3">{picked === undefined ? newest : timeOf(point.time)}</span>
        </span>
      </figcaption>
      <div className="relative mt-4">
        <svg
          role="img"
          aria-label={`${title}: ${newest} ${format(last.value)}, highest ${format(highest)}`}
          viewBox={`0 0 ${width} ${height}`}
          preserveAspectRatio="none"
          className="block h-40 w-full touch-pan-y"
          onPointerMove={pick}
          onPointerLeave={() => setPicked(undefined)}
        >
          {[0, 0.5, 1].map((part) => (
            <line key={part} x1={0} x2={width} y1={y(top * part)} y2={y(top * part)} className={part === 0 ? 'stroke-edge' : 'stroke-rule-1'} vectorEffect="non-scaling-stroke" />
          ))}
          {limit !== undefined && limit <= top && (
            <line x1={0} x2={width} y1={y(limit)} y2={y(limit)} className="stroke-edge" strokeDasharray="4 3" vectorEffect="non-scaling-stroke" />
          )}
          <polygon points={`${x(points[0]).toFixed(1)},${y(0)} ${line} ${x(last).toFixed(1)},${y(0)}`} className="fill-bone-2/8" />
          <polyline points={line} fill="none" className="stroke-bone-2" strokeWidth="1.5" strokeLinejoin="round" vectorEffect="non-scaling-stroke" />
          {picked !== undefined && <line x1={x(point)} x2={x(point)} y1={0} y2={height} className="stroke-edge" vectorEffect="non-scaling-stroke" />}
        </svg>
        <span
          aria-hidden="true"
          className={`absolute size-[5px] -translate-1/2 ${newest === 'now' ? 'bg-ice' : 'bg-bone-2'}`}
          style={{ left: `${(100 * x(last)) / width}%`, top: `${(100 * y(last.value)) / height}%` }}
        />
      </div>
      <div className="type-small text-bone-3 mt-2 flex justify-between gap-2">
        <span>{ends(points[0].time)}</span>
        <span>
          0 to {format(top)}
          {limit !== undefined && limit <= top && `, limit ${format(limit)}`}
        </span>
        <span>{ends(timestampFromMs(to))}</span>
      </div>
    </figure>
  )
}
