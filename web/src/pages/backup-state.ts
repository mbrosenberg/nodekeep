import { type Timestamp, timestampMs } from '@bufbuild/protobuf/wkt'
import type { BackupItem, GetBackupsResponse } from '../gen/nodekeep/v1/backup_pb'
import { count, when } from '../ui/format'
import type { MarkKind } from '../ui/mark'

const latest = (items: BackupItem[], time: 'createTime' | 'testTime') => {
  const at = (value: Timestamp | undefined) => (value ? timestampMs(value) : 0)
  return items
    .flatMap((item) => item.backups.map((backup) => ({ ...backup, title: item.title })))
    .filter((backup) => backup[time])
    .sort((a, b) => at(b[time]) - at(a[time]))[0]
}

/** The newest backup of some items, with the title of its item. */
export const newestOf = (items: BackupItem[]) => latest(items, 'createTime')
/** The backup that was tested last. */
export const testedOf = (items: BackupItem[]) => latest(items, 'testTime')

/** Whether the user can rely on the backups, and what helps if not. */
interface BackupState {
  mark: MarkKind
  title: string
  text?: string
  /** Swapping the places helps if only the first one is broken. Otherwise it is another backup. */
  action?: 'backUp' | 'swap'
}

const namesOf = (items: BackupItem[]) => items.map((item) => item.title).join(', ')

/** What is here and has a backup of a night, with its newest one. One from before a change says nothing about the nights. */
const nightlyOf = (items: BackupItem[]) =>
  items.filter((item) => item.present).flatMap(({ name, backups }) => backups.filter(({ beforeChange }) => !beforeChange).slice(0, 1).map(({ createTime }) => ({ name, time: createTime })))

/** Says what has a backup, and since when all apps do, such as "6 apps and Nodekeep today 03:00". */
function savedOf(nightly: ReturnType<typeof nightlyOf>) {
  const apps = nightly.filter(({ name }) => name !== '@node')
  const [oldest] = (apps.length > 0 ? apps : nightly).flatMap(({ time }) => time ?? []).sort((a, b) => timestampMs(a) - timestampMs(b))
  return `${[apps.length > 0 && count(apps.length, 'app'), nightly.length > apps.length && 'Nodekeep'].filter(Boolean).join(' and ')}${oldest ? ` ${when(oldest)}` : ''}`
}

/** Says how the backups are, by the same rules as the overview of the agent. jobOn tells whether the job for them starts by itself. */
export function stateOf({ items, problem, second }: GetBackupsResponse, jobOn = true): BackupState {
  const copies = second?.target?.title
  if (problem) return { mark: 'wrong', title: 'The backups cannot be read', text: [problem, copies && `You can use the copies at ${copies} instead.`].filter(Boolean).join(' '), action: second ? 'swap' : 'backUp' }
  const failed = items.filter((item) => item.problem)
  if (failed.length > 0) return { mark: 'wrong', title: `The last backup of ${namesOf(failed)} has failed`, action: 'backUp' }
  if (second?.problem) return { mark: 'wrong', title: `The copies at ${copies} are not up to date`, text: second.problem, action: 'backUp' }
  // The test of one item says nothing about the others.
  const broken = items.map((item) => ({ title: item.title, problem: testedOf([item])?.testProblem })).find((item) => item.problem)
  if (broken) return { mark: 'wrong', title: `The backup of ${broken.title} cannot be restored`, text: broken.problem, action: 'backUp' }
  const overdue = items.filter((item) => item.overdue)
  if (overdue.length > 0) return { mark: 'look', title: `The last backup of ${namesOf(overdue)} is too old`, text: jobOn ? undefined : 'The job for the backups is off.', action: 'backUp' }
  const nightly = nightlyOf(items)
  if (nightly.length === 0) return { mark: 'look', title: 'There is no backup yet', action: 'backUp' }
  const missing = items.filter((item) => item.present && !nightly.some(({ name }) => name === item.name))
  if (missing.length > 0) return { mark: 'look', title: `There is no backup of ${namesOf(missing)} yet`, action: 'backUp' }
  return {
    mark: 'good',
    title: testedOf(items) ? 'Your backups work' : 'Everything has a backup',
    text: `Backed up ${savedOf(nightly)}${second ? ', to 2 places' : ''}. ${testedOf(items) ? 'The restore test passed.' : 'None of these backups was tested yet.'}`,
  }
}
