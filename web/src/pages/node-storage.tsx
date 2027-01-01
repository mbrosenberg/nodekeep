import { timestampMs } from '@bufbuild/protobuf/wkt'
import { Link, useSearch } from '@tanstack/react-router'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { type AppSize, type Disk, DiskHealth, type OldData, type StorageUse } from '../gen/nodekeep/v1/node_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { bytes, count, listOf, nearDay, part, sum, when } from '../ui/format'
import { Empty, EntryPage, Rows, Load, Meter, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import type { MarkKind } from '../ui/mark'
import { useNow } from '../ui/use-now'
import { keyOf, titleOf } from './disks'
import { useAppSizes } from './use-app-sizes'
import { useKept } from './use-kept'
import { UseDisk } from './use-disk'
import { useStorage } from './use-storage'

export function StoragePage() {
  const storage = useStorage()
  const { disk: chosen } = useSearch({ from: '/storage' })
  return (
    <EntryPage entry="storage" tab="Disks" text="Where the space is, and what takes it.">
      <Load from={storage}>
        {({ disks, uses, removable, oldData }) => {
          const disk = chosen ? disks.find((disk) => keyOf(disk) === chosen) : undefined
          return (
            <>
              <Disks disks={disks} />
              {disk && <UseDisk key={chosen} disk={disk} missing={disks.filter((disk) => disk.missing).map((disk) => disk.name)} />}
              <Uses uses={uses} disks={disks} />
              <CleanUp removable={removable} />
              {oldData.length > 0 && <OldCopies copies={oldData} />}
              <Removed />
            </>
          )
        }}
      </Load>
    </EntryPage>
  )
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
        rows={disks.map((disk, index) => ({ disk, index }))}
        rowKey={({ index }) => String(index)}
        empty="Nodekeep finds no disk. The node may be a virtual one."
        columns={[
          {
            title: 'Disk',
            cell: ({ disk }) => (
              <>
                {disk.displayName}
                <Below>{titleOf(disk)}</Below>
                {disk.model && <Below>{disk.model}</Below>}
                {disk.serialNumber && <span className="second-line break-all">Serial number {disk.serialNumber}</span>}
              </>
            ),
          },
          { title: 'Used', cell: ({ disk }) => <Used disk={disk} /> },
          { title: 'For', cell: ({ disk }) => disk.uses.join(', ') },
          {
            title: 'Health',
            cell: ({ disk }) => (
              <>
                <Health disk={disk} />
                {disk.waysBack.map(({ title, time }) => (
                  <span key={title} className="second-line md:max-w-72">
                    Nodekeep has an old copy of {title} from {time && when(time)}.
                  </span>
                ))}
              </>
            ),
          },
          { title: '', cell: ({ disk }) => <Action disk={disk} others={disks.some(({ name }) => name && name !== disk.name)} /> },
        ]}
      />
    </Section>
  )
}

const Below = ({ children }: { children: string }) => <span className="second-line md:whitespace-nowrap">{children}</span>

function Used({ disk: { mounts, uses, blocked } }: { disk: Disk }) {
  if (mounts.length === 0) return <span className="text-bone-3 block md:max-w-60">{blocked || (uses.length === 0 && 'Nobody uses it')}</span>
  return mounts.map(({ path, usedBytes, totalBytes }) => {
    // The node only mounts a disk for backups while it needs it, and may not know yet how full it is.
    if (!path && usedBytes === 0n) return <span key={path}>{bytes(totalBytes)}</span>
    return (
      <div key={path} className="flex items-center gap-3 whitespace-nowrap">
        <div className="w-24">
          <Meter value={Number(usedBytes) / Number(totalBytes || 1n)} label={path ? `Used at ${path}` : 'Used'} />
        </div>
        {part(usedBytes, totalBytes)}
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

/** others tells that there is another disk in use to which data can go. */
function Action({ disk, others }: { disk: Disk; others: boolean }) {
  const about = { kind: SubjectKind.DISK, name: disk.name }
  const goBack = disk.waysBack.length > 0 && (
    <ChangeButton word="Go back" subject={`to the old copy of ${listOf(disk.waysBack.map(({ title }) => title))}`} change={{ case: 'moveData', value: { back: disk.waysBack.flatMap(({ back }) => back) } }} />
  )
  // It can only be removed once no app has data on it.
  if (disk.hasData && !disk.blocked && (disk.name || others)) {
    return (
      <Actions about={about}>
        {goBack}
        <ButtonLink word="Move data" label={`Move data from ${disk.displayName}`} to="/storage/move" search={{ disk: disk.name || undefined }} />
      </Actions>
    )
  }
  if (disk.name) {
    return (
      <Actions about={about}>
        {disk.repair && <ChangeButton word="Fix" subject={disk.displayName} change={{ case: 'useDisk', value: { name: disk.name, content: { case: 'keep', value: disk.repair } } }} />}
        {goBack}
        {!disk.hasData && <ChangeButton word="Remove" subject={disk.displayName} change={{ case: 'removeDisk', value: { name: disk.name } }} />}
      </Actions>
    )
  }
  const key = keyOf(disk)
  return (
    key && (
      <Actions about={about}>
        <ButtonLink word="Use disk" label={`Use disk ${disk.model || titleOf(disk)}`} to="/storage" search={{ disk: key }} resetScroll={false} />
      </Actions>
    )
  )
}

function Uses({ uses, disks }: { uses: StorageUse[]; disks: Disk[] }) {
  const { data, error } = useAppSizes()
  const system = 'System'
  const rows: Pick<AppSize, 'app' | 'title' | 'filesBytes' | 'databaseBytes' | 'disks'>[] = [
    ...(data?.sizes ?? []),
    ...uses.map(({ title, sizeBytes }) => ({ app: '', title, filesBytes: sizeBytes, databaseBytes: 0n, disks: [system] })),
  ]
  const used = Number(disks.flatMap((disk) => disk.mounts).find((mount) => mount.path === '/')?.usedBytes ?? 0n)
  const rest = used - sum([...uses.map((use) => Number(use.sizeBytes)), ...(data?.sizes ?? []).map((size) => Number(size.systemBytes))])
  if (data && rest > 0) rows.push({ app: '', title: 'Debian and everything else', filesBytes: BigInt(rest), databaseBytes: 0n, disks: [system] })
  return (
    <Section title="What uses the space" note={!data && (error ? 'Nodekeep cannot measure the apps' : 'Nodekeep still measures the apps')}>
      <Table
        label="What uses the space"
        rows={rows.toSorted((a, b) => Number(b.filesBytes + b.databaseBytes - a.filesBytes - a.databaseBytes))}
        rowKey={(row) => row.title}
        empty="Nothing yet."
        columns={[
          { title: 'App', cell: ({ app, title }) => (app ? <Link to="/apps/$name" params={{ name: app }} className="break-all hover:underline">{title}</Link> : title) },
          { title: 'Files', cell: (row) => <Size of={row.filesBytes} /> },
          { title: 'Database', cell: (row) => <Size of={row.databaseBytes} what="in its database" /> },
          { title: 'On', cell: (row) => <span className="@max-[640px]:text-bone-3">{row.disks.join(', ')}</span> },
        ]}
      />
    </Section>
  )
}

/** An amount in a column. A phone shows no columns, so it says there what the amount is. */
const Size = ({ of, what }: { of: bigint; what?: string }) =>
  of > 0n ? (
    <>
      {bytes(of)}
      {what && <span className="@min-[640px]:hidden"> {what}</span>}
    </>
  ) : (
    <span className="text-bone-3 @max-[640px]:hidden">none</span>
  )

function CleanUp({ removable }: { removable: StorageUse[] }) {
  const total = sum(removable.map((use) => Number(use.sizeBytes)))
  return (
    <Section title="Not needed any more" note={total > 0 && bytes(total)} actions={removable.length > 0 && <ChangeButton word="Clean up" subject="the node" change={{ case: 'cleanUp', value: {} }} />}>
      {removable.length > 0 ? (
        <Rows>
          {removable.map((use) => (
            <div key={use.title} className="flex items-center justify-between gap-4 py-2.5">
              {use.title}
              <span className="whitespace-nowrap">{bytes(use.sizeBytes)}</span>
            </div>
          ))}
        </Rows>
      ) : (
        <Empty>There is nothing to clean up.</Empty>
      )}
    </Section>
  )
}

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
    <Section title="Removed, and kept for 7 days" note={error ? 'Nodekeep cannot read the list' : kept.length}>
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
