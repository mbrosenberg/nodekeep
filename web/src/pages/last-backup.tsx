import type { ReactNode } from 'react'
import type { BackupItem } from '../gen/nodekeep/v1/backup_pb'
import { ButtonLink, ChangeButton } from '../ui/action'
import { when } from '../ui/format'
import { Empty, Facts, Section, Status } from '../ui/parts'
import { testedOf, testOf, useBackups } from './use-backups'

/** When something was backed up, and why there is nothing newer. */
export function BackupTime({ item }: { item: BackupItem }) {
  const time = item.backups[0]?.createTime
  return (
    <>
      {time && when(time)}
      {time && item.overdue && (
        <span className="block">
          <Status tone="high">Too old</Status>
        </span>
      )}
      {!time && !item.problem && <Status tone="high">None yet</Status>}
      {item.problem && (
        <>
          <span className="block">
            <Status tone="critical">Failed</Status>
          </span>
          <span className="text-muted block font-sans break-words">
            {item.problemTime && `${when(item.problemTime)}: `}
            {item.problem}
          </span>
        </>
      )}
    </>
  )
}

/** Whether an app has a backup that works. */
export function LastBackup({ name, title }: { name: string; title: string }) {
  const { data } = useBackups()
  const item = data?.items.find((item) => item.name === name)
  if (!data) return null
  if (!data.target) {
    return (
      <Section title="Last backup" actions={<ButtonLink word="Add place" label="Add a place for backups" to="/backups" />}>
        <Empty>Nodekeep makes no backups yet. Choose where they go.</Empty>
      </Section>
    )
  }
  if (data.problem) {
    return (
      <Section title="Last backup" actions={<ButtonLink word="Show" label="Show the backups" to="/backups" />}>
        <Empty>The backups cannot be read.</Empty>
      </Section>
    )
  }
  // It has come after the backups were loaded.
  if (!item) return null
  const newest = item.backups[0]
  const tested = testedOf([item]) ?? newest
  return (
    <Section
      title="Last backup"
      actions={
        <>
          <ChangeButton word="Back up" subject={title} quiet={newest !== undefined && !item.problem} change={{ case: 'backUp', value: { items: [name] } }} />
          {newest && <ButtonLink word="Restore" quiet label={`Restore ${title}`} to="/backups/$name" params={{ name }} />}
        </>
      }
    >
      <Facts
        facts={[
          ['When', <BackupTime key="when" item={item} />],
          ...(tested ? [['Test', tested.testProblem ? <span key="test" className="text-critical">{testOf(tested)}</span> : testOf(tested)] satisfies [string, ReactNode]] : []),
        ]}
      />
    </Section>
  )
}
