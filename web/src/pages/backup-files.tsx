import { Link, useParams, useSearch } from '@tanstack/react-router'
import { useState } from 'react'
import { api, Topic, useCall } from '../api'
import type { BackupFile, BackupPath, GetBackupsResponse } from '../gen/nodekeep/v1/backup_pb'
import { Actions, ChangeButton } from '../ui/action'
import { DownloadButton } from '../ui/download'
import { bytes, when } from '../ui/format'
import { Icon } from '../ui/icons'
import { Load, Page } from '../ui/parts'
import { Table } from '../ui/table'
import { NoBackup } from './no-backup'
import { useBackups } from './use-backups'

/** What is in a backup of an app, to bring back only a part of it. */
export function BackupFilesPage() {
  const { name } = useParams({ from: '/backups/$name/files' })
  return <Load from={useBackups()}>{(backups) => <Files name={name} backups={backups} />}</Load>
}

function Files({ name, backups }: { name: string; backups: GetBackupsResponse }) {
  const item = backups.items.find((item) => item.name === name)
  const { backup, part, path = '' } = useSearch({ from: '/backups/$name/files' })
  // A restoration makes a new backup, which must not take the place of the one that somebody looks at.
  const [newest = ''] = useState(item?.backups[0]?.id)
  const id = backup ?? newest
  const files = useCall(['backup-files', id, part, path], (signal) => api.listBackupFiles({ folder: { id, part, path } }, { signal }), { topics: [Topic.WORKLOADS], enabled: id !== '' })
  const time = item?.backups.find((backup) => backup.id === id)?.createTime
  const folders = path.split('/').filter(Boolean)
  // The part itself is a folder of this path too.
  const shown = part ? [part, ...folders] : []
  const to = (part?: string, path?: string) => ({ to: '/backups/$name/files', params: { name }, search: { backup: id, part, path: path || undefined } }) as const
  const title = item?.title ?? name
  return (
    <Page
      title={shown.at(-1) ?? `Files of ${title}`}
      name={part ? undefined : 'Files'}
      text={time && `As it was ${when(time)}`}
      path={[
        { title: 'Backups', link: { to: '/backups' } },
        { title, link: { to: '/backups/$name', params: { name }, search: { backup: id } } },
        ...(part ? [{ title: 'Files', link: to() }] : []),
        ...shown.slice(0, -1).map((title, index) => ({ title, link: to(part, folders.slice(0, index).join('/')) })),
      ]}
    >
      {id ? (
        <Load from={files}>
          {({ files, more }) => {
            const pathOf = (file: BackupFile) => (part ? { id, part, path: [...folders, file.name].join('/') } : { id, part: file.name, path: '' })
            return (
              <>
                <Table
                  label="Files"
                  rows={files}
                  rowKey={(file) => file.name}
                  empty="It is empty."
                  columns={[
                    { title: 'Name', cell: (file) => <Name file={file} link={to(pathOf(file).part, pathOf(file).path)} /> },
                    ...(part ? [] : [{ title: 'What', rank: 3 as const, cell: (file: BackupFile) => file.kind }]),
                    { title: 'Size', cell: (file) => !file.folder && <span className="whitespace-nowrap">{bytes(file.sizeBytes)}</span> },
                    { title: 'Changed', rank: 3, cell: (file) => file.changeTime && <span className="whitespace-nowrap">{when(file.changeTime)}</span> },
                    { title: '', cell: (file) => <FileActions file={file} from={pathOf(file)} /> },
                  ]}
                />
                {more && <p className="type-sentence text-bone-2">There are more files. Only 1000 are shown.</p>}
              </>
            )
          }}
        </Load>
      ) : (
        <NoBackup name={name} title={title} backups={backups} />
      )}
    </Page>
  )
}

function Name({ file, link }: { file: BackupFile; link: { to: '/backups/$name/files'; params: { name: string }; search: { backup: string; part?: string; path?: string } } }) {
  if (!file.folder) return <span className="break-all">{file.name}</span>
  return (
    <Link {...link} className="link target flex items-center gap-2 break-all">
      <Icon name="folder" />
      {file.name}
    </Link>
  )
}

function FileActions({ file, from }: { file: BackupFile; from: Pick<BackupPath, 'id' | 'part' | 'path'> }) {
  const name = file.name.split('/').at(-1) ?? file.name
  return (
    <Actions of={file.name} more={file.restorable && <ChangeButton word="Restore" subject={file.name} change={{ case: 'restoreFiles', value: { what: from } }} />}>
      <DownloadButton subject={file.name} name={file.folder ? `${name}.zip` : name} from={from} />
    </Actions>
  )
}
