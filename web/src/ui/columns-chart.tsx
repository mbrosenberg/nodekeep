import { type Timestamp, timestampDate, timestampFromMs, timestampMs } from '@bufbuild/protobuf/wkt'
import { useState } from 'react'
import { clock, number } from './format'
import { evenTop } from './even-top'

export interface Hour {
  start: Timestamp
  value: number
}

interface ColumnsChartProps {
  /** What it counts. */
  title: string
  /** The number above it, and what that is for. */
  total: number
  of: string
  /** The last hours with the oldest first. The last one runs. Those that nobody has counted are missing at the beginning. */
  hours: Hour[]
}

const length = 24

/** How often something has happened in each hour of the last day. */
export function ColumnsChart({ title, total, of, hours }: ColumnsChartProps) {
  const [picked, setPicked] = useState<number>()
  const top = evenTop(Math.max(0, ...hours.map(({ value }) => value)))
  const missing = length - hours.length
  const hour = picked === undefined ? undefined : hours[picked - missing]
  const most = hours.reduce<Hour | undefined>((most, hour) => (hour.value > (most?.value ?? 0) ? hour : most), undefined)
  const end = (hour: Hour) => clock(timestampFromMs(timestampMs(hour.start) + 3_600_000))
  return (
    <figure className="@container min-w-0">
      <figcaption>
        <span className="type-small text-bone-3 block font-medium">{title}</span>
        <span className="mt-1 flex items-baseline gap-2">
          <span className="type-figure-medium whitespace-nowrap">{number(hour?.value ?? total)}</span>
          <span className="type-small text-bone-3">{hour ? `${clock(hour.start)} to ${hour === hours.at(-1) ? 'now' : end(hour)}` : of}</span>
        </span>
      </figcaption>
      <div role="img" aria-label={`${title}: ${number(total)} ${of}${most ? `, most of them from ${clock(most.start)} to ${end(most)} with ${number(most.value)}` : ''}`} className="type-small text-bone-3 mt-3 grid grid-cols-[28px_1fr] gap-x-2">
        <div aria-hidden="true" className="relative h-24 text-right">
          {[1, 0.5, 0].map((part) => (
            <span key={part} className="absolute right-0 -translate-y-1/2" style={{ top: `${100 * (1 - part)}%` }}>
              {number(top * part)}
            </span>
          ))}
        </div>
        <div className="relative h-24" onPointerLeave={() => setPicked(undefined)}>
          <div className="border-rule-1 absolute inset-x-0 top-0 border-t" />
          <div className="border-rule-1 absolute inset-x-0 top-1/2 border-t" />
          <div className="absolute inset-0 flex items-stretch">
            {Array.from({ length }, (_, index) => {
              const value = hours[index - missing]?.value ?? 0
              const isNow = index === length - 1
              return (
                <div key={index} onPointerEnter={() => setPicked(index)} onPointerDown={() => setPicked(index)} className="group/hour hover:bg-ground-2 flex min-w-0 flex-1 items-end px-px">
                  {value > 0 && <div className={`w-full rounded-t-[1px] ${isNow ? 'bg-ice' : 'bg-bone-4 border-bone-2 border-t-2'}`} style={{ height: `max(3px, ${(100 * value) / top}%)` }} />}
                </div>
              )
            })}
          </div>
          <div className="border-edge pointer-events-none absolute inset-x-0 bottom-0 border-t" />
        </div>
        <div aria-hidden="true" className="relative col-start-2 h-6">
          {hours.map(({ start }, index) => {
            const at = index + missing
            const isNow = at === length - 1
            const left = length - 1 - at
            if (!isNow && (timestampDate(start).getHours() % 6 !== 0 || left < 2)) return null
            return (
              <span key={timestampMs(start)} className={`border-edge absolute top-0 h-1 border-l ${left > 0 && left < 4 ? '@max-[480px]:hidden' : ''}`} style={{ left: `${(100 * (at + 0.5)) / length}%` }}>
                <span className={`absolute top-1.5 ${isNow ? 'text-ice right-[-12px]' : '-translate-x-1/2'}`}>{isNow ? 'now' : clock(start)}</span>
              </span>
            )
          })}
        </div>
      </div>
    </figure>
  )
}
