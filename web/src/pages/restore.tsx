import { useParams, useSearch } from '@tanstack/react-router'
import { useState } from 'react'
import type { Backup, BackupItem } from '../gen/nodekeep/v1/backup_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { CopyText } from '../ui/copy-text'
import { Choice } from '../ui/form'
import { bytes, when } from '../ui/format'
import { Columns, Empty, Facts, Load, Page, Section } from '../ui/parts'
import { useShow } from '../ui/way-back'
import { testOf, useBackups } from './use-backups'

export function RestorePage() {
  const { name } = useParams({ from: '/backups/$name' })
  return (
    <Load from={useBackups()}>
      {({ items }) => {
        const item = items.find((item) => item.name === name)
        const title = item?.title ?? name
        return (
          <Page title={`Restore ${title}`} name={title} path={[{ title: 'Backups', link: { to: '/backups' } }]}>
            {item?.backups.length ? <Restore key={item.name} item={item} /> : <Empty>There is no backup of {title}.</Empty>}
          </Page>
        )
      }}
    </Load>
  )
}

function Restore({ item }: { item: BackupItem }) {
  const { backup, replace } = useSearch({ from: '/backups/$name' })
  const choose = useShow<{ backup: string; replace: true }>()
  // A new backup must not take the place of the one that somebody is about to restore.
  const [newest] = useState(item.backups[0]?.id)
  const chosen = item.backups.find(({ id }) => id === (backup ?? newest)) ?? item.backups[0]
  if (!chosen?.createTime) return null
  const node = item.name === '@node'
  const beside = item.present && !replace
  return (
    <Columns
      side={
        <Section title="What to expect" actions={<ChangeButton word="Test" subject="this backup" change={{ case: 'testBackup', value: { id: chosen.id } }} />}>
          <Facts
            facts={[
              ['Restores', node ? 'Settings, people, addresses, and secrets of the node' : 'Volumes, folders, settings, and secrets of the app'],
              ...(node || !item.present ? [] : [['Newer data', beside ? 'Stays in the running app' : 'Is gone from the app, but Nodekeep backs it up first'] satisfies [string, string]]),
              ['Size', bytes(chosen.sizeBytes)],
              ['Test', testOf(chosen)],
            ]}
          />
          {!node && (
            <Actions>
              <ButtonLink word="Show files" aria-label="Show the files of this backup" to="/backups/$name/files" params={{ name: item.name }} search={{ backup: chosen.id }} />
              <ChangeButton word="Restore" subject={`${item.title} from ${when(chosen.createTime)}`} change={{ case: 'restoreApp', value: { id: chosen.id, beside } }} then={{ to: beside ? { to: '/apps' } : { to: '/apps/$name', params: { name: item.name } } }} />
            </Actions>
          )}
        </Section>
      }
    >
      <Section title="From when?">
        <Choice label="From when?" value={chosen.id} onChange={(backup) => choose({ backup })} options={item.backups.map((backup) => ({ value: backup.id, title: backup.createTime ? when(backup.createTime) : backup.id, note: noteOf(backup) }))} />
      </Section>
      {!node && item.present && (
        <Section title="Where to?">
          <Choice
            label="Where to?"
            value={beside ? 'beside' : 'replace'}
            onChange={(value) => choose({ replace: value === 'replace' ? true : undefined })}
            options={[
              { value: 'beside', title: 'Next to the running app', text: 'Only administrators can open it. Look for what you miss, and remove it afterwards.' },
              { value: 'replace', title: 'Replace the running app', text: 'The app is as it was then. You can undo that.' },
            ]}
          />
        </Section>
      )}
      {node && (
        <Section title="On another node">
          <CopyText title="Install Nodekeep there with this command. It asks for the place of the backups and for the recovery key, and then brings back everything, with all apps." label="the command" text={installCommand} />
        </Section>
      )}
    </Columns>
  )
}

const installCommand = 'curl -fsSL https://github.com/mbrosenberg/nodekeep/releases/latest/download/install.sh | sudo bash -s -- --restore'

const noteOf = (backup: Backup) => [backup.beforeChange && 'Made before a change', backup.testProblem ? 'Test failed' : backup.testTime && 'Tested'].filter(Boolean).join(', ')
