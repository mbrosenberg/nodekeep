import type { ReactNode } from 'react'
import { useSearch } from '@tanstack/react-router'
import type { Backup, BackupItem } from '../gen/nodekeep/v1/backup_pb'
import { Actions, ButtonLink } from '../ui/action'
import { Few } from '../ui/few'
import { bytes, when } from '../ui/format'
import { Line, Status } from '../ui/parts'
import { Table } from '../ui/table'

interface BackupListProps {
  item: Pick<BackupItem, 'name' | 'title' | 'backups'>
  /** What an open backup shows. Without it, none opens. */
  detail?: (backup: Backup) => ReactNode
}

/** The backups of one thing, the newest first. */
export function BackupList({ item: { name, title, backups }, detail }: BackupListProps) {
  const { open } = useSearch({ strict: false })
  const nameOf = ({ id, createTime }: Backup) => (createTime ? when(createTime) : id)
  return (
    <Few of={backups} keep={detail && backups.find(({ id }) => id === open)}>
      {(shown) => (
        <Table
          compact
          label={`Backups of ${title}`}
          rows={shown}
          rowKey={({ id }) => id}
          empty={`There is no backup of ${title} yet.`}
          detail={detail && { of: detail, label: (backup) => `The backup from ${nameOf(backup)}` }}
          columns={[
            { title: 'When', width: 340, cell: (backup) => <span className="type-mono">{nameOf(backup)}</span> },
            { title: 'Note', stack: 'line', width: 420, cell: (backup) => <NoteOf backup={backup} opens={detail !== undefined} /> },
            { title: 'Size', stack: 'side', width: 90, align: 'right', cell: ({ sizeBytes }) => <span className="whitespace-nowrap">{bytes(sizeBytes)}</span> },
            {
              title: '',
              width: 130,
              cell: (backup) => (
                <Actions>
                  <ButtonLink word="Restore" label={`Restore ${title} from ${nameOf(backup)}`} to="/backups/$name" params={{ name }} search={{ backup: backup.id }} />
                </Actions>
              ),
            },
          ]}
        />
      )}
    </Few>
  )
}

/** Says why a test has failed only where the backup does not open, because its details say it too. */
function NoteOf({ backup: { beforeChange, testTime, testProblem }, opens }: { backup: Backup; opens: boolean }) {
  return (
    <span className="flex flex-wrap gap-x-4">
      {testProblem ? <Line mark="wrong">{opens ? 'The restore test failed' : `The restore test failed: ${testProblem}`}</Line> : testTime && <Status mark="done">Tested</Status>}
      {beforeChange && <span className="text-bone-2">Made before a change</span>}
    </span>
  )
}
