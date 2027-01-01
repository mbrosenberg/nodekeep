import { timestampMs } from '@bufbuild/protobuf/wkt'
import { Link, type LinkProps, useSearch } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { type Disk, DiskHealth, type GetStorageResponse, type OldData, StorageUseKind } from '../gen/nodekeep/v1/node_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { bytes, count, exactBytes, listOf, nearDay, part, sum, when } from '../ui/format'
import { Mark, type MarkKind } from '../ui/mark'
import { EntryPage, Facts, Load, Meter, Section, Status } from '../ui/parts'
import { SpacePlate } from '../ui/space-plate'
import { Table } from '../ui/table'
import { useNow } from '../ui/use-now'
import { keyOf, titleOf } from './disks'
import { placeOfApp } from './file-places'
import { useAppSizes } from './use-app-sizes'
import { useBackups } from './use-backups'
import { UseDisk } from './use-disk'
import { useFilePlaces } from './use-files'
import { useKept } from './use-kept'
import { useMoveOptions } from './use-move-options'
import { useStorage } from './use-storage'

export function StoragePage() {
  const storage = useStorage()
  const { disk: chosen } = useSearch({ from: '/storage' })
  const cleans = storage.data && storage.data.removable.length > 0
  return (
    <EntryPage
      entry="storage"
      tab="Disks"
      text={storage.data && <Summary of={storage.data} />}
      actions={
        cleans && (
          <span data-takes>
            <ChangeButton word="Clean up" subject="the node" change={{ case: 'cleanUp', value: {} }} />
          </span>
        )
      }
    >
      <Load from={storage}>
        {(storage) => {
          const { disks, oldData } = storage
          const disk = chosen ? disks.find((disk) => keyOf(disk) === chosen) : undefined
          return (
            <>
              <System of={storage} />
              <Disks disks={disks} />
              {disk && <UseDisk key={chosen} disk={disk} missing={disks.filter((disk) => disk.missing).map((disk) => disk.name)} />}
              <Uses of={storage} />
              {oldData.length > 0 && <OldCopies copies={oldData} />}
              <Removed />
            </>
          )
        }}
      </Load>
    </EntryPage>
  )
}

const isSystem = ({ mounts }: Disk) => mounts.some(({ path }) => path === '/')

const systemMount = (disks: Disk[]) => disks.flatMap(({ mounts }) => mounts).find(({ path }) => path === '/')

/** The worst of the disks, and what a clean-up does about it. */
function Summary({ of: { disks, removable, removableOnSystemBytes } }: { of: GetStorageResponse }) {
  const problems = disks.flatMap((disk) => problemOf(disk).map((problem) => ({ ...problem, disk }))).toSorted((a, b) => Number(b.mark === 'wrong') - Number(a.mark === 'wrong'))
  const system = systemMount(disks)
  const [worst] = problems
  const freed = sum(removable.map(({ sizeBytes }) => Number(sizeBytes)))
  // Next to the problem of another disk, it has to be clear that this is no help for it.
  const frees = worst && !isSystem(worst.disk) && removableOnSystemBytes > 0n ? `${exactBytes(removableOnSystemBytes)} on System` : exactBytes(freed)
  return (
    <>
      {worst ? (
        <>
          <Mark kind={worst.mark} className="mr-2 inline-block" />
          <span className="text-bone-1">{worst.text}.</span>
        </>
      ) : (
        system && `System uses ${part(system.usedBytes, system.totalBytes)}.`
      )}
      {problems.length > 1 && ` ${count(problems.length - 1, 'other disk')} ${problems.length === 2 ? 'needs' : 'need'} a look too.`} {removable.length > 0 ? `Clean up frees ${frees}.` : 'There is nothing to clean up.'}
    </>
  )
}

/** From which share on a disk is so full that somebody should do something. */
const full = 0.9

const fullest = ({ mounts }: Disk) => mounts.map(({ usedBytes, totalBytes }) => ({ usedBytes, totalBytes, share: Number(usedBytes) / Number(totalBytes || 1n) })).toSorted((a, b) => b.share - a.share)[0]

const isFull = (most: ReturnType<typeof fullest>): most is NonNullable<typeof most> => most !== undefined && most.share >= full

/** What is wrong with a disk, if something is. */
function problemOf(disk: Disk): { mark: MarkKind; text: string }[] {
  const about = (text: string) => `${disk.displayName}: ${text.charAt(0).toLowerCase()}${text.slice(1)}`
  const wrong = trouble(disk)
  if (wrong) return [{ ...wrong, text: about(wrong.text) }]
  const { mark, text } = conditions[disk.health]
  if (mark === 'wrong' || mark === 'look') return [{ mark, text: about(text) }]
  const most = fullest(disk)
  return isFull(most) ? [{ mark: 'look', text: `${disk.displayName} is ${Math.floor(most.share * 100)} % full: ${part(most.usedBytes, most.totalBytes)}` }] : []
}

/** How full the disk of Debian is, where a clean-up frees most. */
function System({ of: { disks, removableOnSystemBytes } }: { of: GetStorageResponse }) {
  const system = systemMount(disks)
  if (!system || system.totalBytes === 0n) return null
  return <SpacePlate title="System" size={Number(system.usedBytes)} stays="In use" gone={[{ title: 'Clean up', size: Number(removableOnSystemBytes) }]} limit={Number(system.totalBytes)} />
}

const conditions: Record<DiskHealth, { mark: MarkKind; text: string }> = {
  [DiskHealth.UNSPECIFIED]: { mark: 'none', text: 'Does not say it' },
  [DiskHealth.GOOD]: { mark: 'good', text: 'Good' },
  [DiskHealth.WEAK]: { mark: 'look', text: 'Weak, replace it soon' },
  [DiskHealth.FAILING]: { mark: 'wrong', text: 'Failing, replace it' },
}

function Disks({ disks }: { disks: Disk[] }) {
  return (
    <Section title="Disks" note={disks.length}>
      <Table
        label="Disks"
        rows={disks}
        rowKey={(disk) => disk.name || keyOf(disk) || `disk ${disks.indexOf(disk)}`}
        empty="Nodekeep finds no disk. The node may be a virtual one."
        detail={{ of: (disk) => <Facts facts={factsOf(disk)} />, label: (disk) => `Details of ${disk.displayName || titleOf(disk)}`, can: (disk) => factsOf(disk).length > 0 }}
        columns={[
          {
            title: 'Disk',
            width: 260,
            cell: (disk) => (
              <>
                <span className="type-name">{disk.displayName || 'New disk'}</span>
                <span className="second-line">{titleOf(disk, disk.model)}</span>
              </>
            ),
          },
          { title: 'Used', width: 270, cell: (disk) => <Used disk={disk} /> },
          { title: 'For', width: 220, cell: (disk) => <span className="text-bone-2">{disk.uses.join(', ')}</span> },
          {
            title: 'Health',
            width: 240,
            cell: (disk) => (
              <>
                <Health disk={disk} />
                {disk.waysBack.map(({ title, time }) => (
                  <span key={title} className="second-line">
                    Nodekeep has an old copy of {title} from {time && when(time)}.
                  </span>
                ))}
              </>
            ),
          },
          { title: '', width: 130, keep: true, cell: (disk) => <Action disk={disk} others={disks.some(({ name }) => name && name !== disk.name)} /> },
        ]}
      />
    </Section>
  )
}

/** What tells a disk apart from another one of the same kind. */
const factsOf = ({ serialNumber, mounts }: Disk): [string, ReactNode][] =>
  (
    [
      ['Serial number', serialNumber && <span className="break-all">{serialNumber}</span>],
      ['Folder', mounts.some(({ path }) => path) && <span className="type-mono break-all">{mounts.map(({ path }) => path).filter(Boolean).join(', ')}</span>],
    ] as [string, ReactNode][]
  ).filter(([, value]) => value)

const Below = ({ children }: { children: string }) => <span className="second-line md:whitespace-nowrap">{children}</span>

function Used({ disk: { mounts, uses, blocked } }: { disk: Disk }) {
  if (mounts.length === 0) return <span className="text-bone-3 block md:max-w-60">{blocked || (uses.length === 0 && 'Not in use')}</span>
  return mounts.map(({ path, usedBytes, totalBytes }) => {
    // The node only mounts a disk for backups while it needs it, and may not know yet how full it is.
    if (!path && usedBytes === 0n) return <span key={path}>{bytes(totalBytes)}</span>
    return (
      <div key={path} className="flex flex-wrap items-center gap-x-3 whitespace-nowrap">
        <div className="w-24 max-lg:w-16">
          <Meter value={Number(usedBytes) / Number(totalBytes || 1n)} label={path ? `Used at ${path}` : 'Used'} />
        </div>
        {part(usedBytes, totalBytes)}
        {totalBytes > 0n && Number(usedBytes) >= full * Number(totalBytes) && <Status mark="look">Nearly full</Status>}
        {mounts.length > 1 && <span className="text-bone-3">{path}</span>}
      </div>
    )
  })
}

/** How old the answer of a disk is before somebody should know its age. One that sleeps gives no new one. */
const oldAnswer = 3_600_000

function Health({ disk }: { disk: Disk }) {
  const now = useNow(true)
  const { health, problem, damagedSectors = 0n, healthTime, wornPercent, temperatureCelsius } = disk
  const { mark, text } = trouble(disk) ?? conditions[health]
  const facts = [wornPercent !== undefined && `${wornPercent} % worn`, temperatureCelsius !== undefined && `${temperatureCelsius} °C`].filter(Boolean).join(', ')
  return (
    <>
      <Status mark={mark}>{text}</Status>
      {(problem || damagedSectors > 0n) && <span className="second-line md:max-w-72">{problem || count(Number(damagedSectors), 'damaged sector')}</span>}
      {facts && <Below>{facts}</Below>}
      {healthTime && now - timestampMs(healthTime) > oldAnswer && <span className="second-line">This is from {when(healthTime)}.</span>}
    </>
  )
}

/** Says how a disk in use is that does not work. */
function trouble({ name, blocked, missing, repair }: Disk): { mark: MarkKind; text: string } | undefined {
  if (!name || !blocked) return undefined
  if (missing) return { mark: 'wrong', text: 'Missing' }
  return repair ? { mark: 'wrong', text: 'Does not work' } : { mark: 'look', text: 'Not ready yet' }
}

/**
 * What somebody can do with a disk: the one thing that its state calls for, and the rest in a menu.
 * others tells that there is another disk in use to which data can go.
 */
function Action({ disk, others }: { disk: Disk; others: boolean }) {
  const title = disk.displayName || titleOf(disk, disk.model)
  const key = keyOf(disk)
  const canMove = disk.hasData && !disk.blocked && (disk.name !== '' || others)
  // It can only be removed once no app has data on it.
  const canRemove = disk.name !== '' && !disk.hasData
  const moveData = canMove && <ButtonLink word="Move data" label={`Move data from ${title}`} to="/storage/move" search={{ disk: disk.name || undefined }} />
  const isUrgent = problemOf(disk).length > 0
  return (
    <Actions
      about={{ kind: SubjectKind.DISK, name: disk.name }}
      of={title}
      more={
        ((canMove && !isUrgent) || canRemove) && (
          <>
            {!isUrgent && moveData}
            {canRemove && <ChangeButton word="Remove" subject={title} change={{ case: 'removeDisk', value: { name: disk.name } }} />}
          </>
        )
      }
    >
      {disk.name && disk.repair && <ChangeButton word="Fix" subject={title} change={{ case: 'useDisk', value: { name: disk.name, content: { case: 'keep', value: disk.repair } } }} />}
      {disk.waysBack.length > 0 && (
        <ChangeButton word="Go back" subject={`to the old copy of ${listOf(disk.waysBack.map(({ title }) => title))}`} change={{ case: 'moveData', value: { back: disk.waysBack.flatMap(({ back }) => back) } }} />
      )}
      {isUrgent && (moveData || (!disk.blocked && <WayOut disk={disk} title={title} />))}
      {!disk.name && !canMove && key && <ButtonLink word="Use disk" label={`Use disk ${disk.model || titleOf(disk)}`} to="/storage" search={{ disk: key }} resetScroll={false} />}
    </Actions>
  )
}

/** Saves everything, or finds a place for that. */
function BackUp() {
  const backups = useBackups().data
  if (!backups) return null
  if (!backups.target) return <ButtonLink word="Add place" label="Add a place for backups" to="/backups/target" />
  return <ChangeButton word="Back up" subject="everything" change={{ case: 'backUp', value: {} }} />
}

/** What helps with a disk whose data cannot move. Clean up, which is above the disks, makes space on that of the system. */
function WayOut({ disk, title }: { disk: Disk; title: string }) {
  if (!isSystem(disk)) return disk.uses.includes('Backups') && <ButtonLink word="Show" label={`Show the backups on ${title}`} to="/backups" />
  return disk.health !== DiskHealth.GOOD && <BackUp />
}

/** Something that takes space, such as an app. */
interface Use {
  /** Empty for what is no app. */
  app: string
  title: string
  size: number
  /** How much of it is in databases. */
  database?: number
  /** What a clean-up frees of it. */
  frees?: number
  disks: string[]
  link?: LinkProps
}

const system = 'System'

/** The page that shows what takes the space. */
const pagesOf: Partial<Record<StorageUseKind, LinkProps>> = {
  [StorageUseKind.IMAGES]: { to: '/storage/images' },
  [StorageUseKind.SERVICES]: { to: '/nodes/platform' },
  [StorageUseKind.LOG]: { to: '/nodes/log' },
  [StorageUseKind.KEPT]: { to: '/storage', hash: 'removed' },
}

function Uses({ of: { uses, disks, removable, removableOnSystemBytes } }: { of: GetStorageResponse }) {
  const { data, error } = useAppSizes()
  const freedOf = (kind: StorageUseKind) => sum(removable.filter((rest) => rest.kind === kind).map(({ sizeBytes }) => Number(sizeBytes)))
  const oldData = freedOf(StorageUseKind.OLD_DATA)
  const rows: Use[] = [
    ...(data?.sizes ?? []).map(({ app, title, filesBytes, databaseBytes, disks }) => ({ app, title, size: Number(filesBytes + databaseBytes), database: Number(databaseBytes), disks, link: app ? undefined : { to: '/storage/volumes' } })),
    ...uses.map(({ title, sizeBytes, kind }) => ({ app: '', title, size: Number(sizeBytes), frees: freedOf(kind), disks: [system], link: pagesOf[kind] })),
  ]
  // What a clean-up takes, and nothing above has, is a use of its own.
  for (const { title, sizeBytes, kind } of removable) {
    if (kind === StorageUseKind.OLD_DATA) rows.push({ app: '', title, size: Number(sizeBytes), frees: Number(sizeBytes), disks: [] })
  }
  // A part of the old data can be on other disks.
  const oldOnSystem = Number(removableOnSystemBytes) - (sum(removable.map(({ sizeBytes }) => Number(sizeBytes))) - oldData)
  const rest = Number(systemMount(disks)?.usedBytes ?? 0n) - sum([oldOnSystem, ...uses.map(({ sizeBytes }) => Number(sizeBytes)), ...(data?.sizes ?? []).map(({ systemBytes }) => Number(systemBytes))])
  if (data && rest > 0) rows.push({ app: '', title: 'Debian and everything else', size: rest, disks: [system] })
  const { data: { apps: movable } = {} } = useMoveOptions(disks.some(({ name }) => name))
  return (
    <Section title="What uses the space" note={!data && (error ? 'Nodekeep cannot measure the apps' : 'Nodekeep still measures the apps')}>
      <Table
        label="What uses the space"
        rows={rows.toSorted((a, b) => b.size - a.size)}
        rowKey={(row) => `${row.app} ${row.title}`}
        empty="Nothing yet."
        compact
        columns={[
          { title: 'What', width: 300, cell: ({ app, title }) => (app ? <Link to="/apps/$name" params={{ name: app }} className="target break-all hover:underline">{title}</Link> : title) },
          { title: 'Size', width: 110, align: 'right', cell: ({ size }) => (size > 0 ? exactBytes(size) : <span className="text-bone-3">none</span>) },
          { title: 'In databases', width: 130, rank: 2, stack: 'fact', align: 'right', cell: ({ database = 0 }) => <Amount of={database} what="in databases" /> },
          { title: 'Clean up frees', width: 130, align: 'right', cell: ({ frees = 0 }) => <Amount of={frees} what="go with Clean up" /> },
          { title: 'On', width: 170, rank: 3, stack: 'fact', cell: ({ disks }) => <span className="text-bone-3">{disks.join(', ')}</span> },
          { title: '', width: 210, keep: true, cell: (row) => <UseActions of={row} from={row.app ? movable?.find(({ name }) => name === row.app)?.parts[0]?.disk : undefined} /> },
        ]}
      />
    </Section>
  )
}

/** Where the files of it are, and how they get more space. from is the disk that they can leave, which has no name if it is that of the system. */
function UseActions({ of: { app: name, title, link }, from }: { of: Use; from?: string }) {
  const places = useFilePlaces().data
  const app = name ? places?.apps.find((app) => app.name === name) : undefined
  return (
    <span className="flex items-center justify-end gap-3">
      {from !== undefined && <ButtonLink word="Move data" label={`Move data of ${title}`} to="/storage/move" search={{ disk: from || undefined, app: name }} />}
      {app && <ButtonLink word="Show files" label={`Show files of ${title}`} to="/storage/files" search={placeOfApp(app)} />}
      {link && <ButtonLink word="Show" label={`Show ${title}`} {...link} />}
    </span>
  )
}

/** An amount in a column. A phone shows no columns, so it says there what the amount is. */
const Amount = ({ of, what }: { of: number; what: string }) =>
  of > 0 && (
    <span className="text-bone-2 whitespace-nowrap">
      {exactBytes(of)}
      <span className="@min-[640px]:hidden"> {what}</span>
    </span>
  )

/** Old copies that never go by themselves, because they can have what nothing else has. */
function OldCopies({ copies }: { copies: OldData[] }) {
  return (
    <Section title="Old data of apps" note={copies.length}>
      <Table
        label="Old data of apps"
        rows={copies}
        rowKey={({ key }) => key}
        empty=""
        columns={[
          {
            title: 'App',
            cell: ({ title, path }) => (
              <>
                {title}
                <span className="second-line break-all">{path}</span>
              </>
            ),
          },
          { title: 'Size', cell: ({ sizeBytes }) => bytes(sizeBytes) },
          { title: 'Used until', cell: ({ time }) => time && when(time) },
          { title: 'Why it is here', stack: 'line', cell: ({ reason }) => <span className="text-bone-3">{reason}</span> },
          {
            title: '',
            cell: ({ key, title }) => (
              <Actions>
                <ChangeButton word="Remove" subject={`the old data of ${title}`} change={{ case: 'cleanUp', value: { oldData: key } }} />
              </Actions>
            ),
          },
        ]}
      />
    </Section>
  )
}

/** What can still come back. On a full disk, somebody can need its space before the 7 days are over. */
function Removed() {
  const { data, error } = useKept()
  const kept = data?.kept ?? []
  if (kept.length === 0 && !error) return null
  return (
    <Section id="removed" title="Removed, and kept for 7 days" note={error ? 'Nodekeep cannot read the list' : kept.length}>
      <Table
        label="Removed, and kept for 7 days"
        rows={kept}
        rowKey={({ id }) => id}
        empty=""
        columns={[
          {
            title: 'What',
            cell: ({ title, place, blocked }) => (
              <>
                <span className="break-all">{title}</span>
                {place && <span className="text-bone-3 block font-sans break-all">{place}</span>}
                {blocked && <span className="text-bone-3 block font-sans">{blocked}</span>}
              </>
            ),
          },
          { title: 'Size', cell: ({ sizeBytes, disks }) => (sizeBytes === undefined ? disks.length > 0 && `On ${listOf(disks)}` : `${bytes(sizeBytes)} on ${listOf(disks)}`) },
          {
            title: 'Kept until',
            cell: ({ endTime }) =>
              endTime && (
                <span className="whitespace-nowrap">
                  <span className="text-bone-3 @min-[640px]:hidden">until </span>
                  {nearDay(endTime)}
                </span>
              ),
          },
          {
            title: '',
            cell: ({ id, title, blocked }) => (
              <Actions of={title} more={!blocked && <ChangeButton word="Remove now" subject={title} change={{ case: 'removeKept', value: { id } }} />}>
                {blocked ? <ChangeButton word="Remove now" subject={title} change={{ case: 'removeKept', value: { id } }} /> : <ChangeButton word="Undo" subject={title} change={{ case: 'restoreKept', value: { id } }} />}
              </Actions>
            ),
          },
        ]}
      />
    </Section>
  )
}
