import { Link } from '@tanstack/react-router'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { BackupItem, GetBackupsResponse, SecondBackupPlace } from '../gen/nodekeep/v1/backup_pb'
import type { About } from '../runs'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { bytes, count, sum, when } from '../ui/format'
import { LiveState } from '../ui/live'
import { Columns, Empty, Facts, Item, Load, Note, Page, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { BackupTargetForm } from './backup-target'
import { BackupTime } from './last-backup'
import { newestOf, testedOf, useBackups } from './use-backups'

export function BackupsPage() {
  return <Load from={useBackups()}>{(backups) => (backups.target ? <Backups backups={backups} /> : <NoBackups />)}</Load>
}

function NoBackups() {
  return (
    <Page title="Backups" text="Nodekeep makes no backups yet. Choose where they go. It encrypts everything before it leaves this node.">
      <BackupTargetForm />
      <RecoveryKey />
    </Page>
  )
}

function Backups({ backups }: { backups: GetBackupsResponse }) {
  const { target, second, problem } = backups
  return (
    <Page title="Backups">
      <Summary backups={backups} />
      <OnOneDisk backups={backups} />
      <Columns
        side={
          <>
            <Setup backups={backups} />
            {second ? <SecondPlace second={second} swappable={!problem} /> : !target?.withApps && <NoSecondPlace />}
            <RecoveryKey />
          </>
        }
      >
        <Table
          label="Backups"
          rows={backups.items}
          rowKey={(item) => item.name}
          empty="There is nothing to back up."
          columns={[
            {
              title: 'What',
              cell: (item) => (
                <>
                  {item.present && item.name !== '@node' ? (
                    <Link to="/apps/$name/data" params={{ name: item.name }} hash="backups" className="link">
                      {item.title}
                    </Link>
                  ) : (
                    item.title
                  )}
                  {!item.present && <span className="second-line">Removed</span>}
                  {item.name === '@node' && <span className="second-line">Settings, people, and secrets</span>}
                </>
              ),
            },
            { title: 'Last backup', cell: (item) => <LiveState about={aboutOf(item)}><BackupTime item={item} /></LiveState> },
            { title: 'Size', rank: 3, cell: (item) => (item.backups[0] ? bytes(item.backups[0].sizeBytes) : '') },
            {
              title: '',
              cell: (item) => (
                <Actions about={aboutOf(item)} of={item.title} more={item.present && item.backups.length > 0 && <ButtonLink word="Restore" label={`Restore ${item.title}`} to="/backups/$name" params={{ name: item.name }} />}>
                  {item.present ? (
                    <ChangeButton word="Back up" subject={item.title} change={{ case: 'backUp', value: { items: [item.name] } }} />
                  ) : (
                    item.backups.length > 0 && <ButtonLink word="Restore" label={`Restore ${item.title}`} to="/backups/$name" params={{ name: item.name }} />
                  )}
                </Actions>
              ),
            },
          ]}
        />
      </Columns>
    </Page>
  )
}

/** The node itself is among what has backups. */
const aboutOf = ({ name }: BackupItem): About => (name === '@node' ? { kind: SubjectKind.NODE, name: '' } : { kind: SubjectKind.WORKLOAD, name })

/** Says in a sentence whether the user can rely on the backups. */
function Summary({ backups: { items, problem, second } }: { backups: GetBackupsResponse }) {
  const newest = newestOf(items)
  const tested = testedOf(items)
  // The test of one item says nothing about the others.
  const broken = items.map((item) => ({ title: item.title, problem: testedOf([item])?.testProblem })).find((item) => item.problem)
  const failed = items.filter((item) => item.problem)
  const overdue = items.filter((item) => item.overdue)
  const missing = items.filter((item) => item.present && item.backups.length === 0)
  const action = <ChangeButton word="Back up" subject="everything" change={{ case: 'backUp', value: {} }} />
  if (problem) {
    return (
      <Note title="The backups cannot be read" action={second ? swap : action}>
        {problem}
        {second && ` You can use the copies at ${second.target?.title} instead.`}
      </Note>
    )
  }
  if (failed.length > 0) return <Note title={`The last backup of ${failed.map((item) => item.title).join(', ')} has failed`} action={action} />
  if (second?.problem) return <Note title={`The copies at ${second.target?.title} are not up to date`} action={action}>{second.problem}</Note>
  if (broken) return <Note title={`The backup of ${broken.title} cannot be restored`} action={action}>{broken.problem}</Note>
  if (overdue.length > 0) {
    return (
      <Note mark="look" title={`The last backup of ${overdue.map((item) => item.title).join(', ')} is too old`} action={action}>
        Look under Automation whether the job Backup is on.
      </Note>
    )
  }
  if (!newest?.createTime) return <Note mark="look" title="There is no backup yet" action={action} />
  if (missing.length > 0) return <Note mark="look" title={`There is no backup of ${missing.map((item) => item.title).join(', ')} yet`} action={action} />
  return (
    <Note mark="good" title={tested ? 'Your backups work' : 'Everything has a backup'} action={action}>
      The last one is from {when(newest.createTime)}.{tested?.testTime && ` Nodekeep restored ${tested.title} for a test ${when(tested.testTime)}, and compared all files.`}
    </Note>
  )
}

const swap = <ChangeButton word="Swap places" subject="for backups" change={{ case: 'swapBackupTargets', value: {} }} />

/** Stays until there are backups that survive a broken disk. */
function OnOneDisk({ backups: { target, second } }: { backups: GetBackupsResponse }) {
  if (!target?.withApps || (second && !second.target?.withApps)) return null
  return (
    <Note mark="look" title="The backups are on the same disk as the apps" action={!second && <ButtonLink word="Add place" label="Add a second place" {...toSecond} />}>
      If it breaks, both are gone. {second ? 'That also holds for the second place.' : 'A second place gets a copy of every backup.'}
    </Note>
  )
}

const toSecond = { to: '/backups/target', search: { second: true } } as const

/** Without it, nobody can read the backups once this node is gone. */
function RecoveryKey() {
  return (
    <Section title="Recovery key">
      <Item title="Opens your backups on a new node" action={<ChangeButton word="Show value" subject="of the recovery key" change={{ case: 'showRecoveryKey', value: {} }} />}>
        Keep it away from this one, for example in a password manager or on paper.
      </Item>
    </Section>
  )
}

function NoSecondPlace() {
  return (
    <Section title="Second place" actions={<ButtonLink word="Add place" label="Add a second place" {...toSecond} />}>
      <Empty>Every backup is only in one place.</Empty>
    </Section>
  )
}

/** The sentence at the top has the button to swap if the first place is the broken one. */
function SecondPlace({ second: { target, copyTime, freeBytes, problem }, swappable }: { second: SecondBackupPlace; swappable: boolean }) {
  return (
    <Section
      title="Second place"
      actions={
        <>
          {swappable && swap}
          <ButtonLink word="Change" label="Change the second place" {...toSecond} />
        </>
      }
    >
      <Facts
        facts={[
          ['Goes to', `${target?.title}, encrypted`],
          ['Up to date', problem ? <Status mark="wrong">{copyTime ? `Not since ${when(copyTime)}` : 'No'}</Status> : copyTime ? when(copyTime) : 'With the next backup'],
          ...(freeBytes === undefined ? [] : [['Space', `${bytes(freeBytes)} free`] satisfies [string, string]]),
        ]}
      />
    </Section>
  )
}

function Setup({ backups }: { backups: GetBackupsResponse }) {
  const { target, storedBytes, freeBytes, items } = backups
  const number = sum(items.map((item) => item.backups.length))
  return (
    <Section title="How it is set up" actions={<ButtonLink word="Change" label="Change where the backups go" to="/backups/target" search={{ second: undefined }} />}>
      <Facts
        facts={[
          ['Goes to', `${target?.title}, encrypted`],
          ['Kept', 'All for 3 days, then one a day for 14 days, one a week for 8 weeks, and one a month for a year'],
          ['Before a patch', 'Nodekeep backs up an app before it gets another version'],
          ['Space used', `${bytes(storedBytes)} for ${count(number, 'backup')}${freeBytes === undefined ? '' : `, ${bytes(freeBytes)} free`}`],
        ]}
      />
    </Section>
  )
}
