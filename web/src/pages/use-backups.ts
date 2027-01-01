import { api, Topic, useCall } from '../api'
import type { Backup } from '../gen/nodekeep/v1/backup_pb'
import { when } from '../ui/format'
import { useJobs } from './use-automation'

/** Where the backups go, and which there are. */
export const useBackups = (enabled = true) => useCall(['backups'], (signal) => api.getBackups({}, { signal }), { topics: [Topic.BACKUPS, Topic.WORKLOADS], enabled })

/** The job that comes with Nodekeep and makes the backups. */
export const useBackupJob = () => useJobs().data?.jobs.find(({ name }) => name === 'backup')

/** What the test of a backup has found. */
export const testOf = (backup: Backup) => (backup.testProblem ? `Failed: ${backup.testProblem}` : backup.testTime ? `Restored and compared ${when(backup.testTime)}` : 'Not tested yet')
