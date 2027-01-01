import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { ReactNode } from 'react'
import { api, useCall } from '../api'
import type { App, AppVolume } from '../gen/nodekeep/v1/app_pb'
import type { Backup, BackupItem, GetBackupsResponse } from '../gen/nodekeep/v1/backup_pb'
import type { AppDatabase } from '../gen/nodekeep/v1/database_pb'
import type { ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { bytes, count, dayInText, listOf, onDay, sum, when } from '../ui/format'
import { Icon } from '../ui/icons'
import { Empty, Facts, Line, Load, LongName, Note, Section } from '../ui/parts'
import { Strip, Strong } from '../ui/strip'
import { Switch } from '../ui/switch'
import { type Column, Table } from '../ui/table'
import { AppPage } from './app-page'
import { isUnreadable } from './app-facts'
import { BackupList } from './backup-list'
import { BackupNights } from './backup-nights'
import { nightsOf } from './nights'
import { newVersionOf } from './patches'
import { CheckVersions, UpdateButton } from './update'
import { testOf, useBackupJob, useBackups } from './use-backups'
import { useMoveOptions } from './use-move-options'
import { useVolumeSizes } from './use-volume-sizes'
import { tagOf } from './versions'

/** All that an app keeps: its volumes and folders, its databases, and the backups of them. */
export function AppDataPage() {
  return (
    <AppPage tab="Data">
      {({ app, targets }) => (
        <>
          <Volumes app={app} />
          {app.databases.map((database) => (
            <Database key={database.service} app={app} database={database} targets={targets} many={app.databases.length > 1} />
          ))}
          <Backups app={app} />
        </>
      )}
    </AppPage>
  )
}

interface VolumeOfApp {
  volume: AppVolume
  app: App
  size?: bigint
}

/** Whether the next backups have it. */
function InBackups({ volume: { name, problem, skipped, alwaysSaved }, app }: VolumeOfApp) {
  if (problem) return <span className="type-small text-bone-3">{problem}</span>
  if (alwaysSaved) return <span className="text-bone-2">Always</span>
  return <Switch label={`${name} in the backups`} on={!skipped} change={(on) => ({ case: 'skipBackupParts', value: { app: app.name, part: name, skip: !on } })} />
}

const volumeColumns: Column<VolumeOfApp>[] = [
  {
    title: 'Name',
    width: 336,
    cell: ({ volume: { name, folder } }) => (
      <span className="flex gap-2">
        <Icon name={folder ? 'folder' : 'drum'} size={16} className="text-bone-3 mt-0.5 flex-none" />
        <span className="min-w-0 self-baseline">
          <LongName className="font-medium">{name}</LongName>
          <span className="second-line">{folder ? 'Folder of the node' : 'Volume'}</span>
        </span>
      </span>
    ),
  },
  {
    title: 'Used by',
    stack: 'line',
    width: 330,
    cell: ({ volume: { uses } }) =>
      uses.length === 0 ? (
        <span className="text-bone-3">Nobody now</span>
      ) : (
        uses.map(({ container, target, readOnly }) => (
          <span key={`${container} ${target}`} className="text-bone-2 block [&+&]:mt-1">
            {container}
            <span className="type-small text-bone-3 mt-0.5 block">
              {target ? <LongName className="type-mono-small">{target}</LongName> : 'In a place that only its image names'}
              {readOnly && ', read only'}
            </span>
          </span>
        ))
      ),
  },
  { title: 'Size', stack: 'side', width: 110, align: 'right', cell: ({ size }) => size !== undefined && <span className="whitespace-nowrap">{bytes(size)}</span> },
  {
    title: 'In backups',
    stack: 'fact',
    width: 200,
    cell: (row) => (
      <span className="flex items-center gap-3">
        <span className="@min-[640px]:hidden">In backups</span>
        <InBackups {...row} />
      </span>
    ),
  },
  {
    title: '',
    width: 100,
    cell: ({ volume: { name, folder, problem, unnamed }, app }) => (
      <Actions>
        {unnamed ? (
          <ButtonLink word="Change" label={`Change the compose.yaml for the ${name.replace(/^U/, 'u')}`} to="/apps/$name/compose" params={{ name: app.name }} />
        ) : (
          // Nobody can look into a volume that has a problem. That of a folder is only that no backup has it.
          (folder || !problem) && <ButtonLink word="Show files" label={`Show the files of ${name}`} to="/storage/files" search={folder ? { folder: name } : { volume: name }} />
        )}
      </Actions>
    ),
  },
]

function Volumes({ app }: { app: App }) {
  const { name, title, volumes } = app
  const sizes = useVolumeSizes(name).data?.sizes
  const options = useMoveOptions().data
  const movable = options?.apps.find((app) => app.name === name)
  const from = [...new Set(movable?.parts.map(({ disk }) => disk))]
  const disks = from.flatMap((disk) => options?.targets.find((target) => target.name === disk)?.displayName ?? [])
  const total = sizes && bytes(sum(volumes.map(({ name }) => Number(sizes[name] ?? 0))))
  const note = [total, disks.length > 0 && `on ${listOf(disks)}`].filter(Boolean).join(' ')
  return (
    <Section title="Volumes and folders" note={volumes.length > 0 && note} actions={from[0] !== undefined && <ButtonLink word="Move data" label={`Move the data of ${title}`} to="/storage/move" search={{ disk: from[0] || undefined, app: name }} />}>
      <Table label="Volumes and folders" columns={volumeColumns} rows={volumes.map((volume) => ({ volume, app, size: sizes?.[volume.name] }))} rowKey={({ volume }) => volume.name} empty={isUnreadable(app) ? 'Nodekeep cannot read its compose.yaml, so it does not know where the data is.' : `${title} keeps nothing outside of its containers.`} />
      <p className="type-small text-bone-3 -mt-1">The secrets and the compose.yaml are always in the backups.</p>
    </Section>
  )
}

interface DatabaseProps {
  app: App
  database: AppDatabase
  targets: ScanTarget[]
  /** Whether the app has several. */
  many: boolean
}

/** The version of a database, and the way to the next one. Its data does not fit every version. */
function Database({ app, database: { service, container, title, newer, looked, lastFixTime, old }, targets, many }: DatabaseProps) {
  const sizes = useVolumeSizes(app.name).data?.sizes
  const target = targets.find(({ containers }) => containers.includes(container))
  const size = sizes && sum(app.volumes.filter(({ uses }) => uses.some((use) => use.container === container)).map(({ name }) => Number(sizes[name] ?? 0)))
  const product = title.split(' ')[0] || 'Database'
  const facts: [string, ReactNode, ReactNode?][] = [
    [
      'Runs',
      <>
        {product} {target ? <span className="type-mono">{tagOf(target.image)}</span> : title.split(' ')[1]} in {container}
        {size ? `, ${bytes(size)}` : ''}
      </>,
    ],
  ]
  if (target?.update) facts.push(['Newer', <Line key="newer" mark={target.update.doubt ? 'wrong' : 'better'} className="text-bone-1">{newVersionOf(target.update)}</Line>, <UpdateButton key="update" subject={container} workload={app.name} containers={[container]} service={service} />])
  if (lastFixTime) facts.push(['Fixes', <Line key="fixes" mark="look">{title} gets no more security fixes. Its last version came {onDay(lastFixTime)}.</Line>])
  if (newer) {
    facts.push([
      'Next',
      `${newer} is there. Its data does not fit, so Nodekeep moves it over.`,
      <ButtonLink key="change" word="Change" label={`Change ${container} to ${newer}`} to="/apps/$name/database" params={{ name: app.name }} search={{ container }} />,
    ])
  } else if (!looked) facts.push(['Next', 'Nodekeep has not looked for a newer version yet.', <CheckVersions key="check" containers={[container]} />])
  else if (lastFixTime) facts.push(['Next', `Nodekeep knows no newer version that ${app.title} supports.`])
  if (old) {
    facts.push([
      'Old data',
      `${old.title} has left the volume ${old.volume}. Without it, you cannot go back to that version.`,
      <ChangeButton key="remove" word="Remove" subject={`the volume ${old.volume}`} change={{ case: 'removeVolume', value: { name: old.volume } }} />,
    ])
  }
  return (
    <Section id={many ? undefined : 'database'} title={many ? `Database ${container}` : 'Database'}>
      <Facts facts={facts} />
    </Section>
  )
}

/** Says for example "Every night at 03:00, to 2 places". */
function useRhythm({ target, second }: GetBackupsResponse) {
  const job = useBackupJob()
  const places = target ? [target.title, ...(second?.target ? [second.target.title] : [])] : []
  const to = places.length > 1 ? `to ${count(places.length, 'place')}` : `to ${places[0]}`
  return { job, to }
}

function Backups({ app }: { app: App }) {
  const backups = useBackups()
  return (
    <Load from={backups}>
      {(data) => {
        if (!data.target) {
          return (
            <Section title="Backups" actions={<ButtonLink word="Add place" label="Add a place for backups" to="/backups/target" />}>
              <Empty>Nodekeep makes no backups yet. Choose where they go.</Empty>
            </Section>
          )
        }
        return <BackupsOf app={app} data={data} item={data.items.find(({ name }) => name === app.name)} now={backups.dataUpdatedAt} />
      }}
    </Load>
  )
}

function BackupsOf({ app: { name, title }, data, item, now }: { app: App; data: GetBackupsResponse; item?: BackupItem; now: number }) {
  const { job, to } = useRhythm(data)
  const list = item?.backups ?? []
  const overdue = item?.overdue && list[0]?.createTime
  return (
    <Section id="backups" title="Backups" note={job ? `${job.scheduleText}, ${to}` : to.replace(/^t/, 'T')} actions={<ChangeButton word="Back up" subject={title} change={{ case: 'backUp', value: { items: [name] } }} />}>
      {data.problem && <Note title="The backups cannot be read" action={<ButtonLink word="Show" label="Show the backups" to="/backups" />}>{data.problem}</Note>}
      {item?.problem && (
        <Note title={`The last backup failed${item.problemTime ? ` ${when(item.problemTime)}` : ''}`}>{item.problem}</Note>
      )}
      {overdue && !item.problem && <Note mark="look" title={`There is no backup since ${when(overdue)}`} />}
      {item && <Nights item={item} now={now} />}
      <BackupList item={{ name, title, backups: list }} detail={(backup) => <Opened name={name} backup={backup} data={data} />} />
    </Section>
  )
}

function Nights({ item, now }: { item: BackupItem; now: number }) {
  const { made, tests, failedTest } = nightsOf(item, now)
  const { missed, backups } = item
  const [last] = tests
  const [newest] = backups
  return (
    <BackupNights items={[item]} now={now} alone>
      <Strip
        facts={[
          <><Strong>{made.length}</Strong> {made.length === 1 ? 'backup' : 'backups'}{missed !== undefined && <>, {missed === 0 ? 'none missed' : <Line mark="look" className="inline-flex!">{missed} missed</Line>}</>}</>,
          failedTest ? <Line mark="wrong">The restore test failed {onDay(failedTest)}</Line> : last ? <>Restore tested <Strong>{tests.length}</Strong> {tests.length === 1 ? 'time' : 'times'}, the last {onDay(last)}</> : 'Not tested yet',
          newest && <><Strong>{bytes(newest.sizeBytes)}</Strong> in the last one</>,
        ]}
      />
    </BackupNights>
  )
}

/** What a backup has, and where it is. */
function Opened({ name, backup, data: { target, second } }: { name: string; backup: Backup; data: GetBackupsResponse }) {
  const { id, createTime } = backup
  const files = useCall(['backup-files', id, undefined, ''], (signal) => api.listBackupFiles({ folder: { id } }, { signal }), { topics: [] })
  // A second place gets a copy of every backup, but not at once.
  const isCopied = second?.copyTime && createTime && timestampMs(second.copyTime) >= timestampMs(createTime)
  return (
    <Facts
      facts={[
        ['Holds', <Load key="holds" from={files}>{({ files }) => <span className="type-mono break-words">{listOf(files.map(({ name }) => name))}</span>}</Load>, <ButtonLink key="files" word="Show files" label="Show the files of this backup" to="/backups/$name/files" params={{ name }} search={{ backup: id }} />],
        ['Test', testOf(backup), <ChangeButton key="test" word="Test" subject={`the backup from ${createTime ? dayInText(createTime) : ''}`} change={{ case: 'testBackup', value: { id } }} />],
        ['Places', listOf([target?.title ?? '', ...(isCopied && second.target ? [second.target.title] : [])].filter(Boolean))],
      ]}
    />
  )
}
