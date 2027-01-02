import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import type { ReactNode } from 'react'
import { count, shortDay } from './format'
import { Mark } from './mark'

/** One thing that has happened. A short mark is for what nobody has to look at. */
export interface LaneMark {
  /** In milliseconds. */
  at: number
  kind: 'mark' | 'short' | 'wrong' | 'running'
  /** Whether somebody has looked that it works, and whether it did. */
  sign?: 'done' | 'wrong'
  /** What it says to whoever points at it. */
  title?: string
}

interface Lane {
  /** The only lane needs none if the title of the picture says enough. */
  title?: string
  marks: LaneMark[]
  /** All that it shows, for people who cannot see it. Without it, they hear how many marks of each kind there are. */
  label?: string
}

interface LanesProps {
  title: string
  /** Explains a mark, at the right. */
  note?: ReactNode
  lanes: Lane[]
  /** When it begins and ends, in milliseconds. The end is now. */
  from: number
  to: number
  /** What it calls its end. */
  end?: 'now' | 'Today'
  /** The facts below it. */
  children?: ReactNode
}

const day = 86_400_000

/** The midnights between two times. Of many, only some have a place. */
function midnights(from: number, to: number) {
  const first = new Date(from)
  const list: number[] = []
  const isMidnight = first.getHours() === 0 && first.getMinutes() === 0
  for (let at = new Date(first.getFullYear(), first.getMonth(), first.getDate() + (isMidnight ? 0 : 1)); at.getTime() < to; at = new Date(at.getFullYear(), at.getMonth(), at.getDate() + 1)) list.push(at.getTime())
  const step = Math.ceil(list.length / 8)
  return list.filter((_, index) => (list.length - 1 - index) % step === 0)
}

function nameOfDay(at: number, to: number) {
  const ago = Math.round((new Date(to).setHours(0, 0, 0, 0) - at) / day)
  return ago === 0 ? 'Today' : ago === 1 ? 'Yesterday' : shortDay(timestampFromMs(at))
}

const looks = { mark: 'bg-bone-2 h-3 w-0.5', short: 'bg-bone-4 h-1.5 w-0.5 max-md:w-px', wrong: 'bg-red size-2', running: '' }
const words = { mark: '', short: ' without news', wrong: ' failed', running: ' running' }

/** What has happened when, one line for each kind of thing. */
export function Lanes({ title, note, lanes, from, to, end = 'now', children }: LanesProps) {
  const placeOf = (at: number) => `${(Math.min(1, Math.max(0, (at - from) / (to - from))) * 100).toFixed(2)}%`
  const textOf = (marks: LaneMark[]) => (['mark', 'short', 'wrong', 'running'] as const).map((kind) => ({ kind, number: marks.filter((mark) => mark.kind === kind).length })).filter(({ number }) => number > 0).map(({ kind, number }) => `${count(number, 'time')}${words[kind]}`).join(', ')
  const isNamed = lanes.some(({ title }) => title !== undefined)
  return (
    <figure aria-label={title} className={`plate @container p-4 md:px-8 md:pt-8 ${children ? 'pb-0' : 'md:pb-6'}`}>
      <figcaption className="type-small text-bone-3 flex flex-wrap justify-between gap-x-6 gap-y-1">
        <span className="font-medium">{title}</span>
        {note}
      </figcaption>
      <div className="type-small mt-4">
        <ul className="relative">
          {lanes.map(({ title, marks, label }, index) => (
            <li key={title ?? index} className={`grid h-6 ${isNamed ? 'grid-cols-[96px_1fr] max-md:grid-cols-[84px_1fr]' : ''}`}>
              {isNamed && (
                <span title={title} className="text-bone-2 self-center truncate pr-2 leading-4">
                  {title}
                </span>
              )}
              <span role="img" aria-label={label ?? (textOf(marks) || 'Nothing')} className="border-rule-2 relative border-b">
                {marks.map(({ at, kind, sign, title }, index) =>
                  kind === 'running' ? (
                    <span key={index} className="bg-ground-0 absolute bottom-0.5 z-1 -translate-x-1/2 rounded-full p-px" style={{ left: placeOf(at) }}>
                      <Mark kind="running" className="block" />
                    </span>
                  ) : (
                    // The mark itself is so narrow that nobody could point at it.
                    <span key={index} title={title} className="absolute bottom-0 flex min-w-2 -translate-x-1/2 flex-col items-center gap-0.5 max-md:min-w-0" style={{ left: placeOf(at) }}>
                      {sign && <Mark kind={sign} />}
                      <span className={looks[kind]} />
                    </span>
                  ),
                )}
              </span>
            </li>
          ))}
          <li role="presentation" className="bg-ice pointer-events-none absolute -top-2 right-0 bottom-0 w-px" />
        </ul>
        <div aria-hidden="true" className={`text-bone-3 relative h-7 ${isNamed ? 'ml-24 max-md:ml-[84px]' : ''}`}>
          {midnights(from, to).map((at, index, all) => {
            // The last one would stand below the word at the end.
            const left = (to - at) / (to - from)
            return (
              <span key={at} className={`absolute top-0 flex -translate-x-1/2 flex-col items-center ${(all.length - 1 - index) % 3 === 0 ? '' : 'max-md:hidden'}`} style={{ left: placeOf(at) }}>
                <span className="bg-rule-2 h-1 w-px" />
                {left >= 0.06 && <span className={`mt-1 whitespace-nowrap ${left < 0.2 ? 'max-md:hidden' : ''}`}>{nameOfDay(at, to)}</span>}
              </span>
            )
          })}
          <span className="text-ice absolute top-2 right-0">{end}</span>
        </div>
      </div>
      {children}
    </figure>
  )
}
