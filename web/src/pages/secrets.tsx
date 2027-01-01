import { Link, useSearch } from '@tanstack/react-router'
import type { FormEvent } from 'react'
import { api, Topic, useCall } from '../api'
import type { Secret, SecretOwner } from '../gen/nodekeep/v1/secret_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, Fields, SaveOrCancel, SelectField, TextField } from '../ui/form'
import { when } from '../ui/format'
import { type Column, Columns, Facts, Load, Note, Page, Section, Status, Table } from '../ui/parts'
import { useForm } from '../ui/propose'
import { parseEnv } from './env-file'
import { useSecrets } from './use-secrets'

const ofApp = (secret: Secret) => secret.path.startsWith('apps/')

function List({ label, secrets, empty }: { label: string; secrets: Secret[]; empty: string }) {
  // A service of the platform always has the current values.
  const apps = secrets.some(ofApp)
  const columns: (Column<Secret> | false)[] = [
    {
      title: 'Secret',
      cell: (secret) => (
        <>
          <Link to="/secrets/edit" search={{ path: secret.path, name: secret.name }} className="link type-mono break-all">
            {secret.name}
          </Link>
          {secret.description && <span className="second-line">{secret.description}</span>}
        </>
      ),
    },
    { title: 'Belongs to', cell: (secret) => secret.owner },
    apps && { title: 'Used by', wide: true, cell: (secret) => secret.containers.join(', ') || <span className="text-bone-3">nobody</span> },
    apps && {
      title: 'In use',
      cell: (secret) => {
        if (secret.containers.length === 0) return ''
        return secret.outdatedContainers.length > 0 ? <Status mark="look">old value</Status> : <Status mark="good">current</Status>
      },
    },
    { title: 'Changed', wide: true, cell: (secret) => secret.changeTime && <span className="whitespace-nowrap">{when(secret.changeTime)}</span> },
    {
      title: '',
      cell: (secret) =>
        secret.editable && (
          <Actions>
            <ChangeButton compact word="Remove" subject={`${secret.name} of ${secret.owner}`} change={{ case: 'removeSecret', value: { path: secret.path, name: secret.name } }} />
          </Actions>
        ),
    },
  ]
  return <Table label={label} rows={secrets} rowKey={(secret) => `${secret.path}/${secret.name}`} empty={empty} columns={columns.filter((column) => column !== false)} />
}

/** Apps whose containers still run with an older value, each with what helps. */
function Outdated({ secrets }: { secrets: Secret[] }) {
  const old = secrets.filter((secret) => ofApp(secret) && secret.outdatedContainers.length > 0)
  const paths = [...new Set(old.map((secret) => secret.path))]
  return paths.map((path) => ({ path, secrets: old.filter((secret) => secret.path === path) })).map(({ path, secrets }) => (
    <Note
      key={path}
      mark="look"
      title={`${secrets[0]?.owner} still runs with an old ${secrets.map((secret) => secret.name).join(', ')}`}
      action={<ChangeButton word="Restart" subject={secrets[0]?.owner ?? ''} change={{ case: 'restart', value: { workload: path.replace('apps/', ''), container: '' } }} />}
    >
      It gets the new value when it starts again.
    </Note>
  ))
}

export function SecretListPage() {
  const secrets = useSecrets()
  return (
    <Page title="Secrets" text="Nodekeep keeps them in OpenBao, and hands them over when a container starts." actions={<ButtonLink word="Add secret" to="/secrets/add" />}>
      <Load from={secrets}>
        {({ secrets }) => (
          <>
            <Outdated secrets={secrets} />
            <Section title="Of your apps">
              <List label="Secrets of your apps" secrets={secrets.filter(ofApp)} empty="Your apps have no secrets." />
            </Section>
            <Section title="Of the platform">
              <List label="Secrets of the platform" secrets={secrets.filter((secret) => !ofApp(secret))} empty="The platform has no secrets yet." />
            </Section>
          </>
        )}
      </Load>
    </Page>
  )
}

const ways = [
  { value: 'own', title: 'I have a value', text: 'Paste it once. After that, the history lists everyone who sees it.' },
  { value: 'random', title: 'Nodekeep makes one', text: 'Long and random. Nobody has to see it.' },
  { value: 'file', title: 'Take many from an .env file', text: 'Each line becomes a secret. Nodekeep does not keep the file.' },
] as const

type Way = (typeof ways)[number]['value']

export function AddSecretPage() {
  const search = useSearch({ from: '/secrets/add' })
  const secrets = useSecrets()
  return (
    <Page title="Add secret" path={[{ title: 'Secrets', link: { to: '/secrets' } }]}>
      <Load from={secrets}>{({ owners }) => <AddSecret key={`${search.path} ${search.name}`} owners={owners} initial={search.path} name={search.name} />}</Load>
    </Page>
  )
}

function AddSecret({ owners, initial, name: asked }: { owners: SecretOwner[]; initial?: string; name?: string }) {
  const { draft, change, savedBy } = useDraft('secret', { path: initial, name: asked ?? '', way: 'own' as Way, value: '', file: '' })
  const { name, way, value, file } = draft
  const { propose, cancel } = useForm({ to: '/secrets' }, savedBy)
  // The list can still change, and the form shows the first of it.
  const owner = owners.find(({ path }) => path === draft.path) ?? owners[0]
  const path = owner?.path ?? ''
  const fixed = owner?.only
  const chosen: Way = fixed ? 'own' : way
  const many = parseEnv(file)
  const values = chosen === 'file' ? many : [{ name: fixed || name.trim(), value: chosen === 'random' ? '' : value }]
  const ready = values.length > 0 && values.every((entry) => entry.name) && (chosen !== 'own' || value !== '')
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'setSecrets', value: { path, values } })
  }
  return (
    <form onSubmit={save} className="flex max-w-3xl flex-col gap-6">
      <Fields>
        <SelectField title="Belongs to" value={path} onChange={(path) => change({ path })} options={owners.map((owner) => [owner.path, owner.title])} />
        {!fixed && chosen !== 'file' && <TextField title="Name" value={name} onChange={(name) => change({ name })} placeholder="DB_PASSWORD" hint="As the app expects it" required />}
      </Fields>
      {!fixed && <Choice label="Value" options={[...ways]} value={way} onChange={(way) => change({ way })} />}
      {chosen === 'own' && (
        <Fields>
          <TextField title="Value" value={value} onChange={(value) => change({ value })} secret required />
        </Fields>
      )}
      {chosen === 'file' && (
        <div className="flex flex-wrap items-center gap-4">
          <label className="flex-1">
            <span className="block pb-2">File</span>
            <input type="file" onChange={(event) => void event.target.files?.[0]?.text().then((file) => change({ file }))} />
          </label>
          {file && <p className="text-bone-3 basis-full break-all">{many.map((entry) => entry.name).join(', ') || 'There is no line such as NAME=value in this file.'}</p>}
        </div>
      )}
      <SaveOrCancel cancel={cancel} disabled={!ready} pending={propose.isPending} />
    </form>
  )
}

export function SecretPage() {
  const { path, name } = useSearch({ from: '/secrets/edit' })
  const secret = useCall(['secret', path, name], (signal) => api.getSecret({ path, name }, { signal }), { topics: [Topic.SECRETS, Topic.WORKLOADS] })
  return (
    <Load from={secret}>
      {({ secret, versions }) =>
        secret && (
          <Page
            title={secret.name}
            path={[{ title: 'Secrets', link: { to: '/secrets' } }]}
            text={secret.description || `Of ${secret.owner}`}
            actions={
              <>
                <ChangeButton word="Show value" subject={`of ${secret.name}`} change={{ case: 'showSecret', value: { path, name } }} />
                {secret.editable && <ChangeButton word="Remove" subject={secret.name} change={{ case: 'removeSecret', value: { path, name } }} then={{ leave: { to: '/secrets' } }} />}
              </>
            }
          >
            <Columns
              side={
                <Section title="Where it goes">
                  <Facts
                    facts={[
                      ['Belongs to', secret.owner],
                      ['Used by', secret.containers.join(', ') || 'Nobody'],
                      ['Old value in', secret.outdatedContainers.join(', ') || 'Nobody'],
                    ]}
                  />
                </Section>
              }
            >
              {secret.editable && <NewValue key={`${path}/${name}`} secret={secret} />}
              <Section title="Versions">
                <Table
                  label="Versions"
                  rows={versions}
                  rowKey={(version) => String(version.version)}
                  empty="There are no versions."
                  columns={[
                    { title: 'Version', cell: (version) => version.version },
                    { title: 'Saved', cell: (version) => version.createTime && when(version.createTime) },
                    {
                      title: '',
                      cell: (version) =>
                        secret.editable &&
                        version !== versions[0] && (
                          <Actions>
                            <ChangeButton word="Go back" subject={`to version ${version.version}`} change={{ case: 'restoreSecret', value: { path, name, version: version.version } }} />
                          </Actions>
                        ),
                    },
                  ]}
                />
              </Section>
            </Columns>
          </Page>
        )
      }
    </Load>
  )
}

function NewValue({ secret }: { secret: Secret }) {
  const { draft, change, savedBy } = useDraft('value', { way: 'own' as 'own' | 'random', value: '' })
  const { way, value } = draft
  const { propose, cancel } = useForm({ to: '/secrets' }, savedBy)
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'setSecrets', value: { path: secret.path, values: [{ name: secret.name, value: way === 'random' ? '' : value }] } })
  }
  return (
    <Section title="New value">
      <form onSubmit={save} className="flex flex-col gap-4">
        {/* Nodekeep cannot make up what someone else gives out. */}
        {ofApp(secret) && <Choice label="New value" options={[ways[0], ways[1]]} value={way} onChange={(way) => change({ way })} />}
        {way === 'own' && (
          <Fields>
            <TextField title="Value" value={value} onChange={(value) => change({ value })} secret required />
          </Fields>
        )}
        <SaveOrCancel cancel={cancel} disabled={way === 'own' && !value} pending={propose.isPending} />
      </form>
    </Section>
  )
}
