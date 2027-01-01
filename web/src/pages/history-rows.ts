import type { Job } from '../gen/nodekeep/v1/automation_pb'
import type { HistoryEntry } from '../gen/nodekeep/v1/history_pb'
import { count, dayOf, listOf, nearDay } from '../ui/format'
import type { Group } from '../ui/table'
import { keyOf } from './entry-key'

/** The runs of a day that have found nothing new, as one row. */
export interface FoldedRuns {
  fold: string
  text: string
}

export type HistoryRow = HistoryEntry | FoldedRuns

export const isFold = (row: HistoryRow): row is FoldedRuns => 'fold' in row

/** Says which job has done something. One that is gone has only its name left. */
export function jobOf({ run }: HistoryEntry, jobs: Pick<Job, 'name' | 'settings'>[]) {
  if (!run?.job) return 'Job'
  return `Job ${jobs.find(({ name }) => name === run.job)?.settings?.title || run.job}`
}

/** Another entry can be about the same run, such as that of its recording. */
export function keyOfRow(row: HistoryRow) {
  if (isFold(row)) return `fold ${row.fold}`
  return row.run && row.title === row.run.title ? row.run.id : keyOf(row)
}

/** Says for example "18 more runs found nothing new: Look for new versions 15 times and Check the doorbell 3 times". */
function foldText(entries: HistoryEntry[]) {
  const times = new Map<string, number>()
  for (const { title } of entries) times.set(title, (times.get(title) ?? 0) + 1)
  const names = [...times].map(([title, number]) => (number === 1 ? `${title} once` : `${title} ${number} times`))
  return `${count(entries.length, 'run')} found nothing new: ${listOf(names)}`
}

/**
 * Entries of the same day belong together. They are sorted already. What a job has done without finding
 * anything new is one row at the end of its day, unless somebody has opened that.
 */
export function daysOf(entries: HistoryEntry[], opened: readonly string[] | 'all'): Group<HistoryRow>[] {
  const days: { day: string; entries: HistoryEntry[] }[] = []
  for (const entry of entries) {
    const day = entry.time ? dayOf(entry.time) : ''
    const last = days.at(-1)
    if (last?.day === day) last.entries.push(entry)
    else days.push({ day, entries: [entry] })
  }
  return days.map(({ day, entries }) => {
    const folded = opened === 'all' || opened.includes(day) ? [] : entries.filter(({ nothingNew }) => nothingNew)
    const first = entries[0]?.time
    return {
      key: day,
      title: day,
      note: first && !/\d/.test(day) ? nearDay(first) : undefined,
      // One of them takes no more space than the row for it.
      rows: folded.length > 1 ? [...entries.filter((entry) => !folded.includes(entry)), { fold: day, text: foldText(folded) }] : entries,
    }
  })
}
