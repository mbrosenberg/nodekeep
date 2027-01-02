import { type Timestamp, timestampMs } from '@bufbuild/protobuf/wkt'
import type { BackupAttempt, BackupItem } from '../gen/nodekeep/v1/backup_pb'

/** How many nights the picture of the backups has. */
export const nights = 30

/** The midnight before the first of them. */
export function firstNight(now: number) {
  const day = new Date(now)
  return new Date(day.getFullYear(), day.getMonth(), day.getDate() - nights + 1).getTime()
}

export type Night = Omit<BackupAttempt, 'time'> & { time: Timestamp }

/** What happened in these nights with the backups of one thing. They can be gone since, or at another place. */
export function nightsOf({ attempts }: BackupItem, now: number) {
  const from = firstNight(now)
  const at = (time: Timestamp | undefined) => (time ? timestampMs(time) : 0)
  const all = attempts.flatMap((attempt): Night[] => (attempt.time && timestampMs(attempt.time) >= from ? [{ ...attempt, time: attempt.time }] : []))
  const tested = all.filter(({ testTime }) => testTime).toSorted((a, b) => at(b.testTime) - at(a.testTime))
  return {
    all,
    made: all.filter(({ problem }) => !problem),
    /** When a test could restore one, the newest first. */
    tests: tested.flatMap(({ testTime, testProblem }) => (testTime && !testProblem ? [testTime] : [])),
    /** When the newest test could not. */
    failedTest: tested[0]?.testProblem ? tested[0].testTime : undefined,
  }
}
