import type { App, AppVolume } from '../gen/nodekeep/v1/app_pb'
import type { BackupItem } from '../gen/nodekeep/v1/backup_pb'
import type { Patch, ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { bytes, count, sum, when } from '../ui/format'
import type { MarkKind, Warning } from '../ui/mark'
import { newest } from './patches'
import { totalOf } from './severity-names'

/** Whether nobody can say where an app keeps its data. A file that is only refused still tells it. */
export const isUnreadable = ({ composition, volumes }: App) => Boolean(composition?.error) && volumes.length === 0

/** What the scan of the images of an app has found, together. It is nothing if there was none. */
export function riskOf(targets: readonly ScanTarget[]) {
  const scanned = targets.filter(({ scanTime }) => scanTime)
  if (scanned.length === 0) return undefined
  return { risk: Math.max(...scanned.map(({ risk }) => risk)), cves: sum(scanned.map(totalOf)) }
}

/** Says what the newer versions do about the vulnerabilities, such as "2.4.1 closes 2 of them". */
export function closedBy(updates: Patch[], cves: number) {
  const offered = newest(updates).filter((update) => totalOf(update) > 0)
  const closed = Math.min(cves, sum(offered.map(totalOf)))
  const [only, ...others] = offered
  if (!only) return ''
  const which = closed < cves ? `${closed} of them` : cves === 1 ? 'it' : 'all of them'
  return others.length === 0 ? `${only.to} closes ${which}` : `${offered.length} updates close ${which}`
}

/** Says how much data there is, such as "182 GB in 2 volumes". Without volumes, folders count. */
export function dataText(volumes: readonly AppVolume[], sizes?: Record<string, bigint>) {
  const own = volumes.filter(({ folder }) => !folder)
  const [some, word] = own.length > 0 ? [own, 'volume'] : [volumes, 'folder']
  if (some.length === 0) return 'None'
  const places = count(some.length, word)
  return sizes ? `${bytes(sum(some.map(({ name }) => Number(sizes[name] ?? 0))))} in ${places}` : places
}

/** Says when an app was backed up the last time, with a sign if something is wrong with that. */
export function lastBackup(item: BackupItem | undefined, hasTarget: boolean): { text: string; mark?: Warning } {
  const time = item?.backups[0]?.createTime
  if (!hasTarget) return { text: 'No backups', mark: 'look' }
  if (item?.problem) return { text: 'The last backup failed', mark: 'wrong' }
  if (!time) return { text: 'No backup yet' }
  if (item.backups.find(({ testTime }) => testTime)?.testProblem) return { text: 'The test of a backup failed', mark: 'wrong' }
  return item.overdue ? { text: `No backup since ${when(time)}`, mark: 'look' } : { text: `Backed up ${when(time)}` }
}

/** The sign of a risk at the name of a tab. Only what is high deserves one. */
export const warningOfRisk = (risk = 0): Warning | undefined => (risk >= 75 ? 'wrong' : risk >= 50 ? 'look' : undefined)

/** The one of some signs that matters most. */
export const worstOf = (marks: (MarkKind | undefined)[]): Warning | undefined => (marks.includes('wrong') ? 'wrong' : marks.includes('look') ? 'look' : undefined)
