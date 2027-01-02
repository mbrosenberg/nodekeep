import { useParams, useSearch } from '@tanstack/react-router'
import { useState } from 'react'
import type { Backup, BackupItem } from '../gen/nodekeep/v1/backup_pb'
import { Button, ButtonLink, ChangeButton, Slot } from '../ui/action'
import { CopyText } from '../ui/copy-text'
import { Few } from '../ui/few'
import { Choice } from '../ui/form'
import { bytes, when } from '../ui/format'
import { Facts, Load, Page, Section } from '../ui/parts'
import { useLeave, useShow } from '../ui/way-back'
import { NoBackup } from './no-backup'
import { installCommand } from './restore-command'
import { testOf, useBackups } from './use-backups'

export function RestorePage() {
  const { name } = useParams({ from: '/backups/$name' })
  return (
    <Load from={useBackups()}>
      {(backups) => {
        const item = backups.items.find((item) => item.name === name)
        const title = item?.title ?? name
        return (
          <Page title={`Restore ${title}`} path={[{ title: 'Backups', link: { to: '/backups' } }]}>
            {item?.backups.length ? <Restore key={item.name} item={item} /> : <NoBackup name={name} title={title} backups={backups} />}
          </Page>
        )
      }}
    </Load>
  )
}

function Restore({ item }: { item: BackupItem }) {
  const { backup, replace } = useSearch({ from: '/backups/$name' })
  const choose = useShow<{ backup: string; replace: true }>()
  const leave = useLeave({ to: '/backups' })
  // A new backup must not take the place of the one that somebody is about to restore.
  const [newest] = useState(item.backups[0]?.id)
  const chosen = item.backups.find(({ id }) => id === (backup ?? newest)) ?? item.backups[0]
  if (!chosen?.createTime) return null
  const node = item.name === '@node'
  const beside = item.present && !replace
  return (
    <div className="flex max-w-3xl flex-col gap-10">
      <Section title="From when?">
        <Few of={item.backups} keep={chosen}>
          {(shown) => <Choice label="From when?" value={chosen.id} onChange={(backup) => choose({ backup })} options={shown.map((backup) => ({ value: backup.id, title: backup.createTime ? when(backup.createTime) : backup.id, note: noteOf(backup) }))} />}
        </Few>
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
      <Section title="What to expect">
        <Facts
          facts={[
            ['Restores', node ? 'Settings, people, addresses, and secrets of the node, with all apps' : 'Volumes, folders, settings, and secrets of the app', !node && <ButtonLink key="files" word="Show files" kind="link" label="Show the files of this backup" to="/backups/$name/files" params={{ name: item.name }} search={{ backup: chosen.id }} />],
            ...(node || !item.present ? [] : [['Newer data', beside ? 'Stays in the running app' : 'Is gone from the app, but Nodekeep backs it up first'] satisfies [string, string]]),
            ['Size', bytes(chosen.sizeBytes)],
            ['Test', testOf(chosen)],
          ]}
        />
      </Section>
      {node && (
        <Section title="On another node">
          <CopyText title="Install Nodekeep there with this command. It asks for the place of the backups and for the recovery key, and then brings back everything." label="the command" text={installCommand} />
        </Section>
      )}
      <Slot className="flex flex-wrap items-center gap-2">
        {/* A node comes back only on another one. */}
        {!node && <ChangeButton word="Restore" subject={`${item.title} from ${when(chosen.createTime)}`} change={{ case: 'restoreApp', value: { id: chosen.id, beside } }} then={{ to: beside ? { to: '/apps' } : { to: '/apps/$name', params: { name: item.name } } }} />}
        <ChangeButton word="Test" subject="this backup" change={{ case: 'testBackup', value: { id: chosen.id } }} />
        <Button word="Cancel" onClick={leave} />
      </Slot>
    </div>
  )
}

const noteOf = (backup: Backup) => [backup.beforeChange && 'Made before a change', backup.testProblem ? 'Test failed' : backup.testTime && 'Tested'].filter(Boolean).join(', ')
