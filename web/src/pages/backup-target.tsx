import { create } from '@bufbuild/protobuf'
import { useSearch } from '@tanstack/react-router'
import type { FormEvent } from 'react'
import { api, useCall } from '../api'
import { type BackupTarget, BackupBucketSchema, BackupFolderSchema, BackupServerSchema, type GetBackupOptionsResponse } from '../gen/nodekeep/v1/backup_pb'
import { Button, ChangeButton } from '../ui/action'
import { CopyText } from '../ui/copy-text'
import { useDraft } from '../ui/draft'
import { Choice, Fields, SelectField, TextField, Toggle } from '../ui/form'
import { bytes } from '../ui/format'
import { Load, Page, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { useBackups } from './use-backups'

const path = [{ title: 'Backups', link: { to: '/backups' } }]

export function BackupTargetPage() {
  const { second } = useSearch({ from: '/backups/target' })
  return (
    <Load from={useBackups()}>
      {(backups) => {
        const target = second ? backups.second?.target : backups.target
        if (second) {
          return (
            <Page
              title="Second place for backups"
              name="Second place"
              text="Nodekeep copies every backup there. If the first place breaks, you can restore from this one."
              path={path}
              actions={target && <ChangeButton word="Remove" subject="the second place" change={{ case: 'setBackupTarget', value: { second } }} then={{ leave: { to: '/backups' } }} />}
            >
              <BackupTargetForm target={target} second />
            </Page>
          )
        }
        return (
          <Page
            title="Where the backups go"
            name="Change"
            path={path}
            actions={target && <ChangeButton word="Turn off" subject="backups" change={{ case: 'setBackupTarget', value: {} }} then={{ leave: { to: '/backups' } }} />}
          >
            <BackupTargetForm target={target} />
          </Page>
        )
      }}
    </Load>
  )
}

type Kind = 'disk' | 'server' | 'bucket' | 'rest' | 'folder'

interface FormProps {
  target?: BackupTarget
  second?: boolean
}

export function BackupTargetForm({ target, second }: FormProps) {
  return <Load from={useCall(['backup-options'], (signal) => api.getBackupOptions({}, { signal }))}>{(options) => <TargetForm key={JSON.stringify(target)} target={target} second={second} options={options} />}</Load>
}

function TargetForm({ target, second, options: { disks, publicKey } }: FormProps & { options: GetBackupOptionsResponse }) {
  const place = target?.place
  const current = kindOf(place)
  const saved = place?.case === 'folder' ? place.value : undefined
  const { draft, change, savedBy } = useDraft(second ? 'second-target' : 'target', {
    kind: current,
    disk: saved?.disk,
    diskPath: (saved?.disk && saved.path) || '/nodekeep',
    path: (!saved?.disk && saved?.path) || (second ? '' : '/var/backups/nodekeep'),
    server: place?.case === 'server' ? place.value : create(BackupServerSchema, { port: 22, path: 'nodekeep' }),
    bucket: place?.case === 'bucket' ? place.value : create(BackupBucketSchema),
    rest: place?.case === 'restUrl' ? place.value : '',
    user: '',
    password: '',
    // Only for a place with backups of another Nodekeep.
    recoveryKey: undefined as string | undefined,
  })
  const { kind = disks.length > 0 ? 'disk' : 'folder', diskPath, path, server, bucket, rest, user, password, recoveryKey } = draft
  const changeServer = (part: Partial<typeof server>) => change({ server: { ...server, ...part } })
  const changeBucket = (part: Partial<typeof bucket>) => change({ bucket: { ...bucket, ...part } })
  // The list can still change, and the form shows its first disk.
  const disk = draft.disk || (disks[0]?.id ?? '')
  // The first place has no page of its own.
  const propose = usePropose(target || second ? { leave: { to: '/backups' } } : { to: { to: '/backups' } }, savedBy)
  const choices = disks.map(({ id, title, sizeBytes }): [string, string] => [id, `${title}, ${bytes(sizeBytes)}`])
  // The backups must not go somewhere else only because nobody has connected their disk.
  if (disk && !disks.some(({ id }) => id === disk)) choices.unshift([disk, 'The disk of today, which is not connected'])

  const save = (event: FormEvent) => {
    event.preventDefault()
    const places = {
      disk: { case: 'folder', value: create(BackupFolderSchema, { disk, path: diskPath }) },
      folder: { case: 'folder', value: create(BackupFolderSchema, { path }) },
      server: { case: 'server', value: server },
      bucket: { case: 'bucket', value: bucket },
      rest: { case: 'restUrl', value: rest },
    } as const
    propose.mutate({ case: 'setBackupTarget', value: { target: { place: places[kind] }, user, password, recoveryKey, second } })
  }
  const known = current === kind
  const keep = known ? 'Leave it empty to keep the one of today.' : 'OpenBao keeps it.'
  return (
    <form onSubmit={save} className="flex max-w-3xl flex-col gap-6">
      <Section title="Place">
        <Choice
          label="Place"
          value={kind}
          onChange={(kind) => change({ kind })}
          options={[
            ...(choices.length > 0 ? [{ value: 'disk' as const, title: 'A disk on this node', text: 'Nodekeep mounts it only while it needs it. It does not help if the whole node is gone.' }] : []),
            { value: 'folder', title: 'A folder of this node', text: 'Without anything else to set up. On the disk of the node, it brings back what somebody deletes or breaks, but it does not survive a broken disk.' },
            { value: 'server', title: 'A server or a NAS', text: 'Over SFTP. The node signs in with a key of its own.' },
            { value: 'bucket', title: 'A bucket', text: 'At any provider that speaks the protocol of Amazon S3.' },
            { value: 'rest', title: 'A REST server of restic', text: 'It can keep anybody who breaks into this node from deleting the backups.' },
          ]}
        />
      </Section>
      <Section title="Details">
        <Fields>
          {kind === 'disk' && (
            <>
              <SelectField title="Disk" value={disk} onChange={(disk) => change({ disk })} options={choices} />
              <TextField title="Folder" value={diskPath} onChange={(diskPath) => change({ diskPath })} required />
            </>
          )}
          {kind === 'folder' && <TextField title="Folder" value={path} onChange={(path) => change({ path })} required hint="It can also be on a network drive that the node has mounted" />}
          {kind === 'server' && (
            <>
              <TextField title="Server" value={server.host} onChange={(host) => changeServer({ host })} required placeholder="nas.example.net" />
              <TextField title="Port" value={String(server.port || '')} onChange={(port) => changeServer({ port: Number(port.replace(/\D/g, '')) })} numeric />
              <TextField title="User" value={server.user} onChange={(user) => changeServer({ user })} required />
              <TextField title="Folder" value={server.path} onChange={(path) => changeServer({ path })} required hint="Without a slash in front, it is in the home folder of the user" />
            </>
          )}
          {kind === 'bucket' && (
            <>
              <TextField title="Address" value={bucket.endpoint} onChange={(endpoint) => changeBucket({ endpoint })} required placeholder="s3.example.net" />
              <TextField title="Bucket" value={bucket.name} onChange={(name) => changeBucket({ name })} required />
              <TextField title="Region" value={bucket.region} onChange={(region) => changeBucket({ region })} hint="If the provider asks for one" />
              <TextField title="Folder" value={bucket.path} onChange={(path) => changeBucket({ path })} hint="Empty for the whole bucket" />
              <TextField title="ID of the access key" value={user} onChange={(user) => change({ user })} required={!known} hint={known ? keep : undefined} />
              <TextField title="Access key" secret value={password} onChange={(password) => change({ password })} required={!known} hint={keep} />
            </>
          )}
          {kind === 'rest' && (
            <>
              <TextField title="Address" value={rest} onChange={(rest) => change({ rest })} required placeholder="https://backup.example.net:8000/home" />
              <TextField title="User" value={user} onChange={(user) => change({ user })} hint={known ? keep : 'Empty if there is none'} />
              <TextField title="Password" secret value={password} onChange={(password) => change({ password })} hint={keep} />
            </>
          )}
        </Fields>
        {kind === 'server' && <CopyText title="Add this line to .ssh/authorized_keys of the user on the server first" label="the key of this node" text={publicKey} />}
      </Section>
      <Section title="Encryption">
        <div className="flex flex-col gap-2">
          <p className="type-sentence text-bone-2">
            {second ? 'The recovery key of this node opens the copies too.' : 'Nodekeep encrypts the backups with a recovery key that it has made itself. It shows you the key once you have saved.'}
          </p>
          <Toggle title="Another Nodekeep has made backups in this place" text="This node can read them with its recovery key, and adds its own." checked={recoveryKey !== undefined} onChange={(on) => change({ recoveryKey: on ? '' : undefined })} />
        </div>
        {recoveryKey !== undefined && (
          <Fields>
            <TextField title="Recovery key of the other Nodekeep" secret value={recoveryKey} onChange={(recoveryKey) => change({ recoveryKey })} required />
          </Fields>
        )}
      </Section>
      <Button word="Save" submit className="self-start" disabled={propose.isPending} />
    </form>
  )
}

function kindOf(place: BackupTarget['place'] | undefined): Kind | undefined {
  switch (place?.case) {
    case 'folder':
      return place.value.disk ? 'disk' : 'folder'
    case 'restUrl':
      return 'rest'
    default:
      return place?.case
  }
}
