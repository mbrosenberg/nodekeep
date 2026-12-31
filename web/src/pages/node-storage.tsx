import { timestampMs } from '@bufbuild/protobuf/wkt'
import { type Disk, DiskHealth, type StorageUse } from '../gen/nodekeep/v1/node_pb'
import { bytes, count, sum, when } from '../ui/format'
import { Columns, Empty, Lines, Load, Meter, Section, Status, Table } from '../ui/parts'
import type { Tone } from '../ui/tone'
import { useNow } from '../ui/use-now'
import { CleanUpNode } from './health-notes'
import { NodeFrame } from './node'
import { useStorage } from './use-storage'
import { useVolumeSizes } from './use-volume-sizes'

export function StoragePage() {
  const storage = useStorage()
  return (
    <NodeFrame>
      <Load from={storage}>
        {({ disks, uses, removable }) => (
          <>
            <Disks disks={disks} />
            <Columns side={<CleanUp removable={removable} />}>
              <Uses uses={uses} disks={disks} />
            </Columns>
          </>
        )}
      </Load>
    </NodeFrame>
  )
}

const conditions: Record<DiskHealth, { tone: Tone; text: string }> = {
  [DiskHealth.UNSPECIFIED]: { tone: 'muted', text: 'Does not say it' },
  [DiskHealth.GOOD]: { tone: 'good', text: 'Good' },
  [DiskHealth.WEAK]: { tone: 'high', text: 'Weak, replace it soon' },
  [DiskHealth.FAILING]: { tone: 'critical', text: 'Failing, replace it' },
}

function Disks({ disks }: { disks: Disk[] }) {
  return (
    <Section title={count(disks.length, 'disk')}>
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
                {disk.title}, {bytes(disk.sizeBytes)}
                <span className="text-muted block font-sans">{disk.model}</span>
                {disk.serialNumber && <span className="text-muted block font-sans break-all">Serial number {disk.serialNumber}</span>}
              </>
            ),
          },
          {
            title: 'Used',
            cell: ({ disk }) =>
              disk.mounts.length > 0 ? (
                disk.mounts.map((mount) => (
                  <div key={mount.path} className="flex items-center gap-3 whitespace-nowrap">
                    <span>{mount.path}</span>
                    <Meter value={Number(mount.usedBytes) / Number(mount.totalBytes || 1n)} label={`Used at ${mount.path}`} />
                    <span className="text-muted">
                      {bytes(mount.usedBytes)} of {bytes(mount.totalBytes)}
                    </span>
                  </div>
                ))
              ) : (
                <span className="text-muted">nothing</span>
              ),
          },
          { title: 'Health', cell: ({ disk }) => <Health disk={disk} /> },
          { title: 'Life used', wide: true, cell: ({ disk }) => disk.wornPercent !== undefined && `${disk.wornPercent} %` },
          { title: 'Temperature', wide: true, cell: ({ disk }) => disk.temperatureCelsius !== undefined && `${disk.temperatureCelsius} °C` },
        ]}
      />
    </Section>
  )
}

/** How old the answer of a disk is before somebody should know its age. One that sleeps gives no new one. */
const oldAnswer = 3_600_000

function Health({ disk: { health, problem, damagedSectors = 0n, healthTime } }: { disk: Disk }) {
  const now = useNow(true)
  const { tone, text } = conditions[health]
  return (
    <>
      <Status tone={tone}>{text}</Status>
      {(problem || damagedSectors > 0n) && <span className="text-muted block font-sans md:max-w-72">{problem || count(Number(damagedSectors), 'damaged sector')}</span>}
      {healthTime && now - timestampMs(healthTime) > oldAnswer && <span className="text-muted block font-sans">This is from {when(healthTime)}.</span>}
    </>
  )
}

type Amount = Pick<StorageUse, 'title' | 'sizeBytes'>

function Amounts({ uses, total }: { uses: Amount[]; total?: number }) {
  return (
    <Lines>
      {uses.map((use) => (
        <div key={use.title} className="flex items-center gap-4 px-4 py-2.5">
          <span className="min-w-0 flex-1">{use.title}</span>
          {total !== undefined && total > 0 && <Meter share value={Number(use.sizeBytes) / total} label={use.title} />}
          <span className="w-16 text-right whitespace-nowrap">{bytes(use.sizeBytes)}</span>
        </div>
      ))}
    </Lines>
  )
}

function Uses({ uses, disks }: { uses: StorageUse[]; disks: Disk[] }) {
  const sizes = useVolumeSizes().data?.sizes
  const used = Number(disks.flatMap((disk) => disk.mounts).find((mount) => mount.path === '/')?.usedBytes ?? 0n)
  const volumes = sum(Object.values(sizes ?? {}).map(Number))
  const known: Amount[] = sizes ? [...uses, { title: 'Volumes of the containers', sizeBytes: BigInt(volumes) }] : [...uses]
  const rest = used - sum(known.map((use) => Number(use.sizeBytes)))
  if (sizes && rest > 0) known.push({ title: 'Debian and everything else', sizeBytes: BigInt(rest) })
  return (
    <Section title="What uses the space" note={sizes ? undefined : 'Docker still measures the volumes'}>
      <Amounts uses={known.toSorted((a, b) => Number(b.sizeBytes - a.sizeBytes))} total={used} />
    </Section>
  )
}

function CleanUp({ removable }: { removable: StorageUse[] }) {
  const total = sum(removable.map((use) => Number(use.sizeBytes)))
  return (
    <Section
      title="Not needed any more"
      note={total > 0 && bytes(total)}
      actions={removable.length > 0 && <CleanUpNode />}
    >
      {removable.length > 0 ? <Amounts uses={removable} /> : <Empty>There is nothing to clean up.</Empty>}
    </Section>
  )
}
