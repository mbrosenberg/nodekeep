import type { ReactNode } from 'react'
import { listOf } from './format'
import { type PathColumn, placeStops, type Step, type Stop } from './path-layout'

/** From one row to the next. A stop has 44 of it. */
const pitch = 56
const middleOf = (row: number) => row * pitch + 22
/** How far before a stop a line turns, and how far beside the straight line it arrives. */
const turn = 40
const beside = 9

function StopBox({ stop: { title, text, mono }, row }: { stop: Stop; row: number }) {
  return (
    <span className="bg-ground-1 absolute inset-x-0 flex h-11 flex-col justify-center rounded-sm px-3" style={{ top: row * pitch }}>
      <span className="type-name truncate">{title}</span>
      {text && <span className={`text-bone-3 truncate ${mono ? 'type-mono-small leading-4!' : 'type-small'}`}>{text}</span>}
    </span>
  )
}

const Column = ({ column, rows }: { column: PathColumn; rows: Map<string, number> }) => (
  <span className="relative">
    {column.stops.map((stop) => (
      <StopBox key={stop.key} stop={stop} row={rows.get(stop.key) ?? 0} />
    ))}
  </span>
)

/** The lines between two columns. One that does not go straight turns shortly before its end. */
function Lines({ steps, from, to }: { steps: readonly Step[]; from: Map<string, number>; to: Map<string, number> }) {
  return (
    <span className="relative [&>*]:bg-bone-3 [&>*]:absolute">
      {steps.map(([start, end]) => {
        const first = from.get(start)
        const last = to.get(end)
        if (first === undefined || last === undefined) return null
        const top = middleOf(first) - 0.75
        if (first === last) return <span key={`${start} ${end}`} className="inset-x-0 h-[1.5px]" style={{ top }} />
        const isJoined = steps.some(([other, same]) => same === end && from.get(other) === last)
        const bottom = middleOf(last) - 0.75 + (isJoined ? (first < last ? -beside : beside) : 0)
        return [
          <span key={`${start} ${end} out`} className="left-0 h-[1.5px]" style={{ top, right: turn }} />,
          <span key={`${start} ${end} over`} className="w-[1.5px]" style={{ top: Math.min(top, bottom), right: turn - 0.75, height: Math.abs(bottom - top) + 1.5 }} />,
          <span key={`${start} ${end} in`} className="right-0 h-[1.5px]" style={{ top: bottom, width: turn }} />,
        ]
      })}
    </span>
  )
}

interface PathPictureProps {
  /** Says what it shows. */
  label: string
  columns: readonly [PathColumn, PathColumn, PathColumn]
  /** What leads from the left column to the one in the middle, and from there to the right. */
  into: readonly Step[]
  out: readonly Step[]
  /** Short facts below it, and a sentence next to them. */
  facts?: ReactNode[]
  note?: ReactNode
}

/** Who gets to what, and through what. Without much space, it is a list of what is in the middle. */
export function PathPicture({ label, columns, into, out, facts = [], note }: PathPictureProps) {
  const [left, middle, right] = columns
  const { rows, height } = placeStops(columns, into, out)
  const titles = (stops: Stop[], steps: readonly Step[], side: 0 | 1, key: string) => listOf(stops.filter((stop) => steps.some((step) => step[side] === stop.key && step[1 - side] === key)).map(({ title }) => title)) || 'nothing'
  const shown = facts.filter(Boolean)
  return (
    <div role="group" aria-label={label} className="plate @container p-4 md:px-8 md:pt-8 md:pb-0">
      <div aria-hidden="true" className="@max-[640px]:hidden">
        <div className="type-small text-bone-3 flex justify-between font-medium">
          {columns.map(({ title }) => (
            <span key={title} className="w-[216px] max-w-[28%]">
              {title}
            </span>
          ))}
        </div>
        <div className="mt-4 grid grid-cols-[minmax(0,216px)_1fr_minmax(0,216px)_1fr_minmax(0,216px)] @max-[900px]:grid-cols-[28%_1fr_28%_1fr_28%]" style={{ height: height * pitch - (pitch - 44) }}>
          <Column column={left} rows={rows[0]} />
          <Lines steps={into} from={rows[0]} to={rows[1]} />
          <Column column={middle} rows={rows[1]} />
          <Lines steps={out} from={rows[1]} to={rows[2]} />
          <Column column={right} rows={rows[2]} />
        </div>
      </div>
      <ul className="rows @min-[640px]:sr-only">
        {middle.stops.map(({ key, title, text }) => (
          <li key={key} className="py-3 first:pt-0">
            <span className="type-name">{title}</span>
            {text && <span className="second-line">{text}</span>}
            <span className="mt-1.5 grid grid-cols-[64px_1fr] gap-x-3 gap-y-0.5">
              <span className="text-bone-3">{left.title}</span>
              <span>{titles(left.stops, into, 0, key)}</span>
              <span className="text-bone-3">{right.title}</span>
              <span>{titles(right.stops, out, 1, key)}</span>
            </span>
          </li>
        ))}
      </ul>
      {(shown.length > 0 || note) && (
        <div className="border-rule-1 text-bone-2 flex min-h-[50px] flex-wrap items-center justify-between gap-x-8 gap-y-2 border-t py-3.5 @min-[640px]:mt-6">
          <ul className="divide-rule-2 flex flex-wrap gap-y-1 @max-[640px]:flex-col @min-[640px]:divide-x @min-[640px]:[&>li]:pr-3.5 @min-[640px]:[&>li+li]:pl-3.5">
            {shown.map((fact, index) => (
              <li key={index}>{fact}</li>
            ))}
          </ul>
          {note && <p className="min-w-0">{note}</p>}
        </div>
      )}
    </div>
  )
}
