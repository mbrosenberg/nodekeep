import type { BackupItem, GetBackupsResponse, SecondBackupPlace } from '../gen/nodekeep/v1/backup_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { bytes, count, sum, when } from '../ui/format'
import { Columns, Empty, Facts, Load, Note, Page, Section, Status, Table } from '../ui/parts'
import { BackupTargetForm } from './backup-target'
import { newestOf, testedOf, useBackups } from './use-backups'

export function BackupsPage() {
  return <Load from={useBackups()}>{(backups) => (backups.target ? <Backups backups={backups} /> : <NoBackups />)}</Load>
}

function NoBackups() {
  return (
    <Page title="Backups" text="Nodekeep makes no backups yet. Choose where they go. It encrypts everything before it leaves this node.">
      <BackupTargetForm />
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
                  {item.title}
                  {!item.present && <span className="text-muted block font-sans">Removed</span>}
                  {item.name === '@node' && <span className="text-muted block font-sans">Settings, people, and secrets</span>}
                </>
              ),
            },
            { title: 'Last backup', cell: (item) => <Last item={item} /> },
            { title: 'Size', wide: true, cell: (item) => (item.backups[0] ? bytes(item.backups[0].sizeBytes) : '') },
            {
              title: '',
              cell: (item) => (
                <Actions>
                  {item.present && <ChangeButton word="Back up" subject={item.title} compact change={{ case: 'backUp', value: { items: [item.name] } }} />}
                  {item.backups.length > 0 && <ButtonLink word="Restore" quiet label={`Restore ${item.title}`} to="/backups/$name" params={{ name: item.name }} />}
                </Actions>
              ),
            },
          ]}
        />
      </Columns>
    </Page>
  )
}

function Last({ item }: { item: BackupItem }) {
  const time = item.backups[0]?.createTime
  return (
    <>
      {time ? when(time) : !item.problem && <Status tone="high">None yet</Status>}
      {item.problem && (
        <>
          <Status tone="critical">{`Failed${item.problemTime ? ` ${when(item.problemTime)}` : ''}`}</Status>
          <span className="text-muted block font-sans break-words">{item.problem}</span>
        </>
      )}
    </>
  )
}

/** Says in a sentence whether the user can rely on the backups. */
function Summary({ backups: { items, problem, second } }: { backups: GetBackupsResponse }) {
  const newest = newestOf(items)
  const tested = testedOf(items)
  // The test of one item says nothing about the others.
  const broken = items.map((item) => ({ title: item.title, problem: testedOf([item])?.testProblem })).find((item) => item.problem)
  const failed = items.filter((item) => item.problem)
  const overdue = items.filter((item) => item.overdue)
  const missing = items.filter((item) => item.present && item.backups.length === 0)
  const action = <ChangeButton word="Back up" subject="everything" change={{ case: 'backUp', value: {} }} quiet={newest !== undefined} />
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
      <Note tone="high" title={`The last backup of ${overdue.map((item) => item.title).join(', ')} is too old`} action={action}>
        Look under Automation whether the job Backup is on.
      </Note>
    )
  }
  if (!newest?.createTime) return <Note tone="high" title="There is no backup yet" action={action} />
  if (missing.length > 0) return <Note tone="high" title={`There is no backup of ${missing.map((item) => item.title).join(', ')} yet`} action={action} />
  return (
    <Note tone="calm" title={tested ? 'Your backups work' : 'Everything has a backup'} action={action}>
      The last one is from {when(newest.createTime)}.{tested?.testTime && ` Nodekeep restored ${tested.title} for a test ${when(tested.testTime)}, and compared all files.`}
    </Note>
  )
}

const swap = <ChangeButton word="Swap places" subject="for backups" change={{ case: 'swapBackupTargets', value: {} }} quiet />

/** Stays until there are backups that survive a broken disk. */
function OnOneDisk({ backups: { target, second } }: { backups: GetBackupsResponse }) {
  if (!target?.withApps || (second && !second.target?.withApps)) return null
  return (
    <Note tone="high" title="The backups are on the same disk as the apps" action={!second && <ButtonLink word="Add place" label="Add a second place" {...toSecond} />}>
      If it breaks, both are gone. {second ? 'That also holds for the second place.' : 'A second place gets a copy of every backup.'}
    </Note>
  )
}

const toSecond = { to: '/backups/target', search: { second: true } } as const

function NoSecondPlace() {
  return (
    <Section title="Second place" actions={<ButtonLink word="Add place" quiet label="Add a second place" {...toSecond} />}>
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
          ['Up to date', problem ? <Status tone="critical">{copyTime ? `Not since ${when(copyTime)}` : 'No'}</Status> : copyTime ? when(copyTime) : 'With the next backup'],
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
