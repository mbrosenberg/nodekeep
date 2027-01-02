import { timestampMs } from '@bufbuild/protobuf/wkt'
import { Link } from '@tanstack/react-router'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { BackupItem, GetBackupsResponse } from '../gen/nodekeep/v1/backup_pb'
import type { About } from '../runs'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { CopyButton } from '../ui/copy-text'
import { asStart, bytes, count, lately, number, part, when } from '../ui/format'
import { LiveState } from '../ui/live'
import { Facts, Line, Load, Note, Page, Section, Status } from '../ui/parts'
import { Strip, Strong } from '../ui/strip'
import { type Column, Table } from '../ui/table'
import { NameLink } from '../ui/table-parts'
import { BackupList } from './backup-list'
import { BackupNights } from './backup-nights'
import { Places } from './backup-places'
import { testedOf, stateOf } from './backup-state'
import { nightsOf } from './nights'
import { installCommand } from './restore-command'
import { useBackupJob, useBackups } from './use-backups'

export function BackupsPage() {
  const backups = useBackups()
  return <Load from={backups} page={{ title: 'Backups' }}>{(data) => (data.target ? <Backups backups={data} now={backups.dataUpdatedAt} /> : <NoBackups />)}</Load>
}

function NoBackups() {
  return (
    <Page title="Backups" text="Nodekeep makes no backups yet. Choose where they go. It encrypts everything before it leaves this node.">
      <p>
        <ButtonLink word="Add place" label="Add a place for backups" to="/backups/target" />
      </p>
    </Page>
  )
}

function Backups({ backups, now }: { backups: GetBackupsResponse; now: number }) {
  const job = useBackupJob()
  const { mark, title, text, action } = stateOf(backups, job?.settings?.on)
  return (
    <Page
      title="Backups"
      state={
        <Line mark={mark}>
          <span className="text-bone-1 font-medium">{title}.</span> {text}
        </Line>
      }
      actions={
        <>
          {action === 'swap' && <ChangeButton word="Swap places" subject="for backups" kind="filled" change={{ case: 'swapBackupTargets', value: {} }} />}
          <ChangeButton word="Back up" subject="everything" kind={action === 'backUp' ? 'filled' : 'outlined'} change={{ case: 'backUp', value: {} }} />
        </>
      }
    >
      <OnOneDisk backups={backups} />
      <Nights backups={backups} now={now} />
      <Section title="What is backed up">
        <Table label="What is backed up" rows={inOrder(backups.items)} rowKey={(item) => item.name} empty="There is nothing to back up." columns={columns} detail={{ of: (item) => <BackupList item={item} />, label: (item) => `Backups of ${item.title}`, can: (item) => item.backups.length > 0 }} />
      </Section>
      <Places backups={backups} />
      <Section title="How it is set up">
        <Facts
          facts={[
            ['When', job ? (job.settings?.on ? job.scheduleText : <Line key="off" mark="look">The job for the backups is off</Line>) : '', <Link key="job" to="/automation/job" search={{ name: 'backup' }} className="link target">Show job</Link>],
            ['Kept', 'All for 3 days, then one a day for 14 days, one a week for 8 weeks, and one a month for a year'],
            ['Before a change', 'Nodekeep backs up an app before it gets another version'],
            ['Recovery key', 'Opens your backups on a new node. Keep it away from this one, for example in a password manager or on paper', <ChangeButton key="key" word="Show value" subject="of the recovery key" change={{ case: 'showRecoveryKey', value: {} }} />],
            ['On another node', 'Install Nodekeep there with one command. It asks for the place and the recovery key, and brings back everything', <CopyButton key="copy" text={installCommand} label="the command" />],
          ]}
        />
      </Section>
    </Page>
  )
}

/** Stays until there are backups that survive a broken disk. */
function OnOneDisk({ backups: { target, second } }: { backups: GetBackupsResponse }) {
  if (!target?.withApps || (second && !second.target?.withApps)) return null
  return (
    <Note mark="look" title="The backups are on the same disk as the apps" action={!second && <ButtonLink word="Add place" label="Add a second place" to="/backups/target" search={{ second: true }} />}>
      If it breaks, both are gone. {second ? 'That also holds for the second place.' : 'A second place gets a copy of every backup.'}
    </Note>
  )
}

/** The apps come first, and then the node. What was removed is the last. */
function inOrder(items: BackupItem[]) {
  const rank = ({ name, present }: BackupItem) => (present ? Number(name === '@node') : 2)
  return items.toSorted((a, b) => rank(a) - rank(b))
}

/** What was backed up in each of the last nights, one line for each app. */
function Nights({ backups: { items, second, storedBytes, totalBytes }, now }: { backups: GetBackupsResponse; now: number }) {
  const present = inOrder(items).filter((item) => item.present)
  const apps = present.length - 1
  const tested = present.flatMap((item) => nightsOf(item, now).tests.slice(0, 1).map((time) => ({ title: item.title, time }))).toSorted((a, b) => timestampMs(b.time) - timestampMs(a.time))[0]
  return (
    <BackupNights items={present} now={now}>
      <Strip
        facts={[
          apps > 0 ? <><Strong>{number(apps)}</Strong> {apps === 1 ? 'app' : 'apps'} and Nodekeep</> : 'Nodekeep',
          <><Strong>{second ? 2 : 1}</Strong> {second ? 'places' : 'place'}</>,
          tested && <>Restore tested {lately(tested.time)}, with {tested.title}</>,
          storedBytes > 0 && <Used stored={storedBytes} total={totalBytes} />,
        ]}
      />
    </BackupNights>
  )
}

function Used({ stored, total }: { stored: bigint; total?: bigint }) {
  const [amount, ...rest] = (total ? part(stored, total) : bytes(stored)).split(' ')
  return (
    <>
      <Strong>{amount}</Strong> {rest.join(' ')} used
    </>
  )
}

/** The node itself is among what has backups. */
const aboutOf = ({ name }: BackupItem): About => (name === '@node' ? { kind: SubjectKind.NODE, name: '' } : { kind: SubjectKind.WORKLOAD, name })

/** Returns for example "2 volumes, 1 folder, settings, secrets". */
function contentsOf({ name, present, contents }: BackupItem) {
  if (!present) return 'Removed'
  if (name === '@node') return 'Settings, people, and secrets'
  return contents && asStart([contents.volumes > 0 && count(contents.volumes, 'volume'), contents.folders > 0 && count(contents.folders, 'folder'), 'settings', contents.secrets > 0 && 'secrets'].filter(Boolean).join(', '))
}

function Tested({ item }: { item: BackupItem }) {
  const tested = testedOf([item])
  if (!tested?.testTime) return <span className="text-bone-3">Not yet</span>
  return tested.testProblem ? <Status mark="wrong">Failed</Status> : lately(tested.testTime)
}

/** When something was backed up, and why there is nothing newer. */
function BackupTime({ item }: { item: BackupItem }) {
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

const columns: Column<BackupItem>[] = [
  {
    title: 'What',
    width: 336,
    cell: (item) => (
      <>
        {item.present && item.name !== '@node' ? <NameLink to="/apps/$name/data" params={{ name: item.name }} hash="backups">{item.title}</NameLink> : <span className="type-name">{item.title}</span>}
        <span className="second-line empty:hidden">{contentsOf(item)}</span>
      </>
    ),
  },
  {
    title: 'Last backup',
    stack: 'line',
    width: 270,
    cell: (item) => (
      <LiveState about={aboutOf(item)}>
        <BackupTime item={item} />
        {item.backups[0]?.beforeChange && !item.problem && <span className="second-line">before a change</span>}
      </LiveState>
    ),
  },
  { title: 'Size', stack: 'side', width: 90, align: 'right', cell: (item) => item.backups[0] && <span className="whitespace-nowrap">{bytes(item.backups[0].sizeBytes)}</span> },
  { title: 'Tested', rank: 3, width: 200, cell: (item) => <Tested item={item} /> },
  { title: '', width: 180, cell: (item) => <ItemActions item={item} /> },
]

/** What was removed can only come back. */
function ItemActions({ item: { name, title, present, backups }, item }: { item: BackupItem }) {
  const backUp = <ChangeButton word="Back up" subject={title} change={{ case: 'backUp', value: { items: [name] } }} />
  const hasBackup = backups.length > 0
  const more = hasBackup && (present || name !== '@node') && (
    <>
      {present && backUp}
      {name !== '@node' && <ButtonLink word="Show files" label={`Show the files of ${title}`} to="/backups/$name/files" params={{ name }} />}
    </>
  )
  return (
    <Actions about={aboutOf(item)} of={title} more={more}>
      {hasBackup ? <ButtonLink word="Restore" label={`Restore ${title}`} to="/backups/$name" params={{ name }} /> : backUp}
    </Actions>
  )
}
