import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { BackupItem, GetBackupsResponse } from '../gen/nodekeep/v1/backup_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { bytes, count, sum, when } from '../ui/format'
import { Columns, Facts, Load, Note, Page, Section, Status, Table } from '../ui/parts'
import { BackupTargetForm } from './backup-target'
import { useBackups } from './use-backups'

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
  return (
    <Page title="Backups">
      <Summary backups={backups} />
      <Columns side={<Setup backups={backups} />}>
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
function Summary({ backups: { items, problem } }: { backups: GetBackupsResponse }) {
  const all = items.flatMap((item) => item.backups.map((backup) => ({ ...backup, title: item.title })))
  const newest = latest(all, (backup) => backup.createTime)
  const tested = latest(all, (backup) => backup.testTime)
  // The test of one item says nothing about the others.
  const broken = items.map((item) => ({ title: item.title, problem: latest(item.backups, (backup) => backup.testTime)?.testProblem })).find((item) => item.problem)
  const failed = items.filter((item) => item.problem)
  const missing = items.filter((item) => item.present && item.backups.length === 0)
  const action = <ChangeButton word="Back up" subject="everything" change={{ case: 'backUp', value: {} }} quiet={newest !== undefined} />
  if (problem) return <Note title="The place with the backups does not answer" action={action}>{problem}</Note>
  if (failed.length > 0) return <Note title={`The last backup of ${failed.map((item) => item.title).join(', ')} has failed`} action={action} />
  if (broken) return <Note title={`The backup of ${broken.title} cannot be restored`} action={action}>{broken.problem}</Note>
  if (!newest?.createTime) return <Note tone="high" title="There is no backup yet" action={action} />
  if (missing.length > 0) return <Note tone="high" title={`There is no backup of ${missing.map((item) => item.title).join(', ')} yet`} action={action} />
  return (
    <Note tone="calm" title={tested ? 'Your backups work' : 'Everything has a backup'} action={action}>
      The last one is from {when(newest.createTime)}.{tested?.testTime && ` Nodekeep restored ${tested.title} for a test ${when(tested.testTime)}, and compared all files.`}
    </Note>
  )
}

function latest<T>(list: T[], time: (item: T) => Parameters<typeof timestampMs>[0] | undefined): T | undefined {
  const at = (item: T) => {
    const value = time(item)
    return value ? timestampMs(value) : 0
  }
  return list.filter((item) => at(item) > 0).sort((a, b) => at(b) - at(a))[0]
}

function Setup({ backups }: { backups: GetBackupsResponse }) {
  const { target, storedBytes, freeBytes, items } = backups
  const number = sum(items.map((item) => item.backups.length))
  return (
    <Section title="How it is set up" actions={<ButtonLink word="Change" label="Change where the backups go" to="/backups/target" />}>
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
