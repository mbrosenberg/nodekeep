import { timestampMs, type Timestamp } from '@bufbuild/protobuf/wkt'
import { api, Topic, useCall } from '../api'
import type { Backup, BackupItem } from '../gen/nodekeep/v1/backup_pb'
import { when } from '../ui/format'

/** Where the backups go, and which there are. */
export const useBackups = (enabled = true) => useCall(['backups'], (signal) => api.getBackups({}, { signal }), { topics: [Topic.BACKUPS, Topic.WORKLOADS], enabled })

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

/** What the test of a backup has found. */
export const testOf = (backup: Backup) => (backup.testProblem ? `Failed: ${backup.testProblem}` : backup.testTime ? `Restored and compared ${when(backup.testTime)}` : 'Not tested yet')
