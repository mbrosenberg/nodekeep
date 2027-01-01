import type { BackupItem } from '../gen/nodekeep/v1/backup_pb'
import { when } from '../ui/format'
import { Status } from '../ui/parts'

/** When something was backed up, and why there is nothing newer. */
export function BackupTime({ item }: { item: BackupItem }) {
  const time = item.backups[0]?.createTime
  return (
    <>
      {time && when(time)}
      {time && item.overdue && (
        <span className="block">
          <Status mark="look">Too old</Status>
        </span>
      )}
      {!time && !item.problem && <Status mark="look">None yet</Status>}
      {item.problem && (
        <>
          <span className="block">
            <Status mark="wrong">Failed</Status>
          </span>
          <span className="second-line break-words">
            {item.problemTime && `${when(item.problemTime)}: `}
            {item.problem}
          </span>
        </>
      )}
    </>
  )
}
