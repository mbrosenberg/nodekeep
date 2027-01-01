import type { BackupTarget, GetBackupsResponse } from '../gen/nodekeep/v1/backup_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { bytes, when } from '../ui/format'
import { Line, Section, Status } from '../ui/parts'
import { type Column, Table } from '../ui/table'
import { describePlace } from './backup-place'
import { newestOf } from './backup-state'

interface Place {
  key: 'first' | 'second'
  target: BackupTarget
  stored: bigint
  free?: bigint
  total?: bigint
  /** When it had all backups, and why it does not have them now. */
  time?: string
  problem: string
  /** Whether there is another one to swap it with. */
  swappable: boolean
}

function placesOf({ target, second, items, storedBytes, freeBytes, totalBytes, problem }: GetBackupsResponse): Place[] {
  const newest = newestOf(items)?.createTime
  const places: Place[] = []
  // The button at the top swaps them if the first one is broken.
  const swappable = second !== undefined && !problem
  if (target) places.push({ key: 'first', target, stored: storedBytes, free: freeBytes, total: totalBytes, time: newest && when(newest), problem, swappable })
  if (second?.target) places.push({ key: 'second', target: second.target, stored: second.storedBytes, free: second.freeBytes, total: second.totalBytes, time: second.copyTime && when(second.copyTime), problem: second.problem, swappable })
  return places
}

const columns: Column<Place>[] = [
  {
    title: 'Place',
    width: 300,
    cell: ({ key, target }) => (
      <>
        <span className="type-name break-words">{describePlace(target).name}</span>
        <span className="second-line">{key === 'first' ? 'First place' : 'Second place'}</span>
      </>
    ),
  },
  {
    title: 'Kind',
    stack: 'line',
    width: 300,
    cell: ({ target, total }) => {
      const { kind, folder } = describePlace(target)
      return (
        <>
          <span className="text-bone-2">{[kind, total && bytes(total)].filter(Boolean).join(', ')}</span>
          {folder && <span className="second-line type-mono-small break-all">{folder}</span>}
        </>
      )
    },
  },
  {
    title: 'Used',
    stack: 'fact',
    width: 130,
    align: 'right',
    cell: ({ stored, free }) => (
      <>
        {stored > 0 && <span className="whitespace-nowrap">{bytes(stored)}<span className="@min-[640px]:hidden"> used</span></span>}
        {free !== undefined && <span className="second-line whitespace-nowrap">{bytes(free)} free</span>}
      </>
    ),
  },
  {
    title: 'Up to date',
    stack: 'line',
    width: 220,
    cell: ({ time, problem }) => (problem ? <Status mark="wrong">{time ? `Not since ${time}` : 'No'}</Status> : time ? <Status mark="good">{time}</Status> : <Line mark="waits">With the next backup</Line>),
  },
  {
    title: '',
    width: 150,
    cell: ({ key, target, swappable }) => (
      <Actions
        of={describePlace(target).name}
        more={
          <>
            {swappable && <ChangeButton word="Swap places" subject="for backups" change={{ case: 'swapBackupTargets', value: {} }} />}
            {key === 'second' ? <ChangeButton word="Remove" subject="the second place" change={{ case: 'setBackupTarget', value: { second: true } }} /> : <ChangeButton word="Turn off" subject="backups" change={{ case: 'setBackupTarget', value: {} }} />}
          </>
        }
      >
        <ButtonLink word="Change" label={`Change the ${key} place`} to="/backups/target" search={{ second: key === 'second' || undefined }} />
      </Actions>
    ),
  },
]

/** Where the backups are. The second place gets a copy of every backup. */
export function Places({ backups }: { backups: GetBackupsResponse }) {
  // The line at the top offers a second place if the only one is on the disk of the apps.
  const offers = !backups.second && !backups.target?.withApps
  return (
    <Section title="Places" actions={offers && <ButtonLink word="Add place" label="Add a second place" to="/backups/target" search={{ second: true }} />}>
      <Table label="Places" rows={placesOf(backups)} rowKey={({ key }) => key} empty="There is no place yet." columns={columns} />
    </Section>
  )
}
