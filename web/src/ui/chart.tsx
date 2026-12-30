import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { timestampFromMs, timestampMs } from '@bufbuild/protobuf/wkt'
import { useState } from 'react'
import { ceiling } from './format'

export interface Point {
  time: Timestamp
  value: number
}

const width = 600
const height = 170
const inset = { left: 4, right: 4, top: 14, bottom: 6 }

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

/** The course of one value over time. */
export function Chart({ title, points, format, limit, at: timeOf, ends = timeOf, until = 0 }: ChartProps) {
  const [picked, setPicked] = useState<number>()
  const last = points.at(-1)
  if (points.length < 2 || !points[0] || !last) {
    return (
      <figure className="card px-4 py-3">
        <figcaption className="text-muted">{title}</figcaption>
        <p className="text-muted py-10 text-center font-sans">Nodekeep has just begun to measure.</p>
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
    <figure className="card px-4 py-3">
      <figcaption className="flex justify-between gap-4">
        <span className="text-muted">{title}</span>
        <span>
          <span className="text-muted">{picked === undefined ? newest : timeOf(point.time)}</span> <span className="font-semibold">{format(point.value)}</span>
        </span>
      </figcaption>
      <svg
        role="img"
        aria-label={`${title}: ${newest} ${format(last.value)}, highest ${format(highest)}`}
        viewBox={`0 0 ${width} ${height}`}
        preserveAspectRatio="none"
        className="mt-2 h-[170px] w-full touch-pan-y"
        onPointerMove={pick}
        onPointerLeave={() => setPicked(undefined)}
      >
        {[0, 0.5, 1].map((part) => (
          <line key={part} x1={0} x2={width} y1={y(top * part)} y2={y(top * part)} className="stroke-line" vectorEffect="non-scaling-stroke" />
        ))}
        {limit !== undefined && limit <= top && (
          <line x1={0} x2={width} y1={y(limit)} y2={y(limit)} className="stroke-medium" strokeDasharray="5 5" vectorEffect="non-scaling-stroke" />
        )}
        <polygon points={`${x(points[0]).toFixed(1)},${y(0)} ${line} ${x(last).toFixed(1)},${y(0)}`} className="fill-primary/12" />
        <polyline points={line} fill="none" className="stroke-primary" strokeWidth="2" strokeLinejoin="round" vectorEffect="non-scaling-stroke" />
        {picked !== undefined && <line x1={x(point)} x2={x(point)} y1={0} y2={height} className="stroke-muted" vectorEffect="non-scaling-stroke" />}
      </svg>
      <div className="text-muted flex justify-between text-xs">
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
