import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { ReactNode } from 'react'
import type { BackupItem } from '../gen/nodekeep/v1/backup_pb'
import { asStart, count, when } from '../ui/format'
import { type LaneMark, Lanes } from '../ui/lanes'
import { Mark } from '../ui/mark'
import { firstNight, type Night, nights, nightsOf } from './nights'

const signs = [
  ['Backed up', <span key="mark" className="bg-bone-2 h-3 w-0.5" />],
  ['Restore tested', <Mark key="sign" kind="done" className="mb-0.5" />],
  ['Before a change', <span key="short" className="bg-bone-4 h-1.5 w-0.5" />],
] as const

interface BackupNightsProps {
  items: BackupItem[]
  now: number
  /** Whether the page is about the only one of them, and has its name already. */
  alone?: boolean
  /** The facts below it. */
  children?: ReactNode
}

/** What was backed up in each of the last nights, one line for each app. */
export function BackupNights({ items, now, alone, children }: BackupNightsProps) {
  const lanes = items.map((item) => {
    const { all, made, tests } = nightsOf(item, now)
    const label = [count(made.length, 'backup'), `${tests.length} tested`, all.length > made.length && `${all.length - made.length} failed`].filter(Boolean).join(', ')
    return { title: alone ? undefined : item.title, label, marks: all.map(markOf).toSorted((a, b) => Number(a.kind === 'wrong') - Number(b.kind === 'wrong')) }
  })
  if (lanes.every(({ marks }) => marks.length === 0)) return null
  return (
    <Lanes
      title={`The last ${nights} nights`}
      note={
        <span aria-hidden="true" className="flex flex-wrap gap-x-6 gap-y-1">
          {signs.map(([title, sign]) => (
            <span key={title} className="flex items-baseline gap-2">
              {sign}
              {title}
            </span>
          ))}
        </span>
      }
      lanes={lanes}
      from={firstNight(now)}
      to={now}
      end="Today"
    >
      {children}
    </Lanes>
  )
}

function markOf({ time, beforeChange, problem, testTime, testProblem }: Night): LaneMark {
  const sign = testTime ? (testProblem ? 'wrong' : 'done') : undefined
  return {
    at: timestampMs(time),
    kind: problem ? 'wrong' : beforeChange ? 'short' : 'mark',
    sign,
    title: [asStart(when(time)), problem && `failed: ${problem}`, beforeChange && 'before a change', sign && (testProblem ? 'the restore test failed' : 'restore tested')].filter(Boolean).join(', '),
  }
}
