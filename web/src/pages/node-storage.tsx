import { useSearch } from '@tanstack/react-router'
import { type AppSize, type Disk, DiskHealth, type StorageUse } from '../gen/nodekeep/v1/node_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { bytes, part, sum } from '../ui/format'
import { Empty, Lines, Load, Meter, Section, Status, Table } from '../ui/parts'
import type { Tone } from '../ui/tone'
import { CleanUpNode } from './disk-note'
import { keyOf, titleOf } from './disks'
import { NodeFrame } from './node'
import { useAppSizes } from './use-app-sizes'
import { UseDisk } from './use-disk'
import { useStorage } from './use-storage'

export function StoragePage() {
  const storage = useStorage()
  const { disk: chosen } = useSearch({ from: '/nodes/storage' })
  return (
    <NodeFrame>
      <Load from={storage}>
        {({ disks, uses, removable }) => {
          const disk = chosen ? disks.find((disk) => keyOf(disk) === chosen) : undefined
          return (
            <>
              <Disks disks={disks} />
              {disk && <UseDisk key={chosen} disk={disk} />}
              <Uses uses={uses} disks={disks} />
              <CleanUp removable={removable} />
            </>
          )
        }}
      </Load>
    </NodeFrame>
  )
}

const conditions: Record<DiskHealth, { tone: Tone; text: string }> = {
  [DiskHealth.UNSPECIFIED]: { tone: 'muted', text: 'Does not say it' },
  [DiskHealth.GOOD]: { tone: 'good', text: 'Good' },
  [DiskHealth.FAILING]: { tone: 'critical', text: 'About to fail, replace it' },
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
              </>
            ),
          },
          { title: 'Used', cell: ({ disk }) => <Used disk={disk} /> },
          { title: 'For', cell: ({ disk }) => disk.uses.join(', ') },
          { title: 'Health', cell: ({ disk }) => <Health disk={disk} /> },
          { title: '', cell: ({ disk }) => <Action disk={disk} /> },
        ]}
      />
    </Section>
  )
}

const Below = ({ children }: { children: string }) => <span className="text-muted block font-sans">{children}</span>

function Used({ disk: { mounts, name, blocked } }: { disk: Disk }) {
  if (mounts.length === 0) return !name && <span className="text-muted">{blocked || 'Nobody uses it'}</span>
  return mounts.map(({ path, usedBytes, totalBytes }) => (
    <div key={path} className="flex items-center gap-3 whitespace-nowrap">
      <div className="w-24">
        <Meter value={Number(usedBytes) / Number(totalBytes || 1n)} label={`Used at ${path}`} />
      </div>
      {part(usedBytes, totalBytes)}
      {mounts.length > 1 && <span className="text-muted">{path}</span>}
    </div>
  ))
}

function Health({ disk: { name, blocked, missing, health, wornPercent, temperatureCelsius } }: { disk: Disk }) {
  const { tone, text } = name && blocked ? { tone: 'critical' as const, text: missing ? 'Missing' : 'Does not work' } : conditions[health]
  const facts = [wornPercent !== undefined && `${wornPercent} % worn`, temperatureCelsius !== undefined && `${temperatureCelsius} °C`]
  const below = (name && blocked) || facts.filter(Boolean).join(', ')
  return (
    <>
      <Status tone={tone}>{text}</Status>
      {below && <Below>{below}</Below>}
    </>
  )
}

function Action({ disk }: { disk: Disk }) {
  if (disk.name) {
    return (
      <Actions>
        <ChangeButton word="Remove" subject={disk.displayName} change={{ case: 'removeDisk', value: { name: disk.name } }} />
      </Actions>
    )
  }
  const key = keyOf(disk)
  return (
    key && (
      <Actions>
        <ButtonLink word="Use disk" label={`Use disk ${disk.model || titleOf(disk)}`} to="/nodes/storage" search={{ disk: key }} resetScroll={false} />
      </Actions>
    )
  )
}

function Uses({ uses, disks }: { uses: StorageUse[]; disks: Disk[] }) {
  const { data, error } = useAppSizes()
  const system = 'System'
  const rows: Pick<AppSize, 'title' | 'filesBytes' | 'databaseBytes' | 'disks'>[] = [
    ...(data?.sizes ?? []),
    ...uses.map(({ title, sizeBytes }) => ({ title, filesBytes: sizeBytes, databaseBytes: 0n, disks: [system] })),
  ]
  const used = Number(disks.flatMap((disk) => disk.mounts).find((mount) => mount.path === '/')?.usedBytes ?? 0n)
  const rest = used - sum([...uses.map((use) => Number(use.sizeBytes)), ...(data?.sizes ?? []).map((size) => Number(size.systemBytes))])
  if (data && rest > 0) rows.push({ title: 'Debian and everything else', filesBytes: BigInt(rest), databaseBytes: 0n, disks: [system] })
  return (
    <Section title="What uses the space" note={!data && (error ? 'Nodekeep cannot measure the apps' : 'Nodekeep still measures the apps')}>
      <Table
        label="What uses the space"
        rows={rows.toSorted((a, b) => Number(b.filesBytes + b.databaseBytes - a.filesBytes - a.databaseBytes))}
        rowKey={(row) => row.title}
        empty="Nothing yet."
        columns={[
          { title: 'App', cell: (row) => row.title },
          { title: 'Files', cell: (row) => <Size of={row.filesBytes} /> },
          { title: 'Database', cell: (row) => <Size of={row.databaseBytes} what="in its database" /> },
          { title: 'On', cell: (row) => <span className="max-md:text-muted">{row.disks.join(', ')}</span> },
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
      {what && <span className="md:hidden"> {what}</span>}
    </>
  ) : (
    <span className="text-muted max-md:hidden">none</span>
  )

function CleanUp({ removable }: { removable: StorageUse[] }) {
  const total = sum(removable.map((use) => Number(use.sizeBytes)))
  return (
    <Section title="Not needed any more" note={total > 0 && bytes(total)} actions={removable.length > 0 && <CleanUpNode />}>
      {removable.length > 0 ? (
        <Lines>
          {removable.map((use) => (
            <div key={use.title} className="flex items-center justify-between gap-4 px-4 py-2.5">
              {use.title}
              <span className="whitespace-nowrap">{bytes(use.sizeBytes)}</span>
            </div>
          ))}
        </Lines>
      ) : (
        <Empty>There is nothing to clean up.</Empty>
      )}
    </Section>
  )
}
