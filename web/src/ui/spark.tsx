import { type Timestamp, timestampMs } from '@bufbuild/protobuf/wkt'

const width = 96
const height = 24

interface SparkProps {
  label: string
  points: { time?: Timestamp; value: number }[]
  /** The value at the top, if none is higher. Without that, a small value would look like a large one. */
  top: number
}

/** The course of one value in a row, without numbers. */
export function Spark({ label, points, top }: SparkProps) {
  const timed = points.flatMap(({ time, value }) => (time ? [{ at: timestampMs(time), value }] : []))
  const [first] = timed
  const last = timed.at(-1)
  if (!first || !last || first === last) return null
  const highest = Math.max(top, ...timed.map(({ value }) => value))
  const line = timed.map(({ at, value }) => `${(((at - first.at) / (last.at - first.at)) * width).toFixed(1)},${(height - 1 - (value / highest) * (height - 2)).toFixed(1)}`).join(' ')
  return (
    <svg role="img" aria-label={label} width={width} height={height} className="flex-none">
      <line x2={width} y1={height - 0.5} y2={height - 0.5} className="stroke-rule-2" />
      <polyline points={line} fill="none" className="stroke-bone-2" strokeWidth="1.25" strokeLinejoin="round" />
    </svg>
  )
}
