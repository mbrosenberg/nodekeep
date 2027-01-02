import type { GetBackupsResponse } from '../gen/nodekeep/v1/backup_pb'
import { ButtonLink, ChangeButton } from '../ui/action'
import { Empty } from '../ui/parts'

interface NoBackupProps {
  name: string
  title: string
  backups: GetBackupsResponse
}

/** Stands in place of the backups of something that has none, with the way to the first one. */
export function NoBackup({ name, title, backups: { target, items } }: NoBackupProps) {
  const isThere = items.some((item) => item.name === name && item.present)
  const action = !target ? (
    <ButtonLink word="Add place" label="Add a place for backups" to="/backups/target" />
  ) : (
    isThere && <ChangeButton word="Back up" subject={title} change={{ case: 'backUp', value: { items: [name] } }} />
  )
  return <Empty action={action}>There is no backup of {title} yet.</Empty>
}
