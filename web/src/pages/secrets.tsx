import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { type FormEvent, type ReactNode, useState } from 'react'
import { api, Topic, useCall } from '../api'
import type { Secret, SecretAccess, SecretOwner } from '../gen/nodekeep/v1/secret_pb'
import { Actions, Button, ButtonLink, ChangeButton } from '../ui/action'
import { Choice, Fields, SelectField, TextField, Toggle } from '../ui/form'
import { count, nameOf, when } from '../ui/format'
import { type Column, Columns, Empty, Facts, Lines, Load, Note, Page, Section, Status, Table, Tabs } from '../ui/parts'
import { sections } from '../ui/sections'
import { usePropose } from '../ui/propose'
import { parseEnv } from './env-file'

const useSecrets = () => useCall(['secrets'], (signal) => api.listSecrets({}, { signal }), { topics: [Topic.SECRETS, Topic.WORKLOADS] })

function SecretsPage({ children }: { children: ReactNode }) {
  return (
    <Page title="Secrets" text="All of them are in OpenBao. Nobody sees a value without a passkey." actions={<ButtonLink word="Add secret" to="/secrets/add" />}>
      <Tabs label="Secrets" tabs={sections.secrets.tabs} />
      {children}
    </Page>
  )
}

const ofApp = (secret: Secret) => secret.path.startsWith('apps/')

function List({ label, secrets, empty }: { label: string; secrets: Secret[]; empty: string }) {
  // A service of the platform always has the current values.
  const apps = secrets.some(ofApp)
  const columns: (Column<Secret> | false)[] = [
    {
      title: 'Secret',
      cell: (secret) => (
        <>
          <Link to="/secrets/edit" search={{ path: secret.path, name: secret.name }} className="link break-all">
            {secret.name}
          </Link>
          {secret.description && <span className="text-muted block font-sans">{secret.description}</span>}
        </>
      ),
    },
    { title: 'Belongs to', cell: (secret) => secret.owner },
    apps && { title: 'Used by', wide: true, cell: (secret) => secret.containers.join(', ') || <span className="text-muted">nobody</span> },
    apps && {
      title: 'In use',
      cell: (secret) => {
        if (secret.containers.length === 0) return ''
        return secret.outdatedContainers.length > 0 ? <Status tone="medium">old value</Status> : <Status tone="good">current</Status>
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
      tone="high"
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
    <SecretsPage>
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
    </SecretsPage>
  )
}

function AccessRow({ access }: { access: SecretAccess }) {
  // A new Compose file may have dropped a service that had access.
  const [direct, setDirect] = useState(access.services.filter((name) => access.availableServices.includes(name)))
  const [write, setWrite] = useState(access.canWrite)
  const changed = write !== access.canWrite || direct.toSorted().join() !== access.services.toSorted().join()
  return (
    <Section
      title={access.title}
      note={`${count(access.secrets, 'secret')}${access.lastReadTime ? `, last read ${when(access.lastReadTime)}` : ''}`}
      actions={
        changed ? (
          <ChangeButton word="Save" subject={`the access of ${access.title}`} change={{ case: 'setSecretAccess', value: { app: access.app, services: direct, canWrite: write && direct.length > 0 } }} />
        ) : (
          access.services.length > 0 && <ChangeButton word="Renew" subject={`the access of ${access.title}`} change={{ case: 'renewAccess', value: { app: access.app } }} />
        )
      }
    >
      <Lines>
        {access.availableServices.map((service) => (
          <Toggle
            key={service}
            title={`${service} asks OpenBao itself`}
            text="It gets its own access and sees only the secrets of this app."
            checked={direct.includes(service)}
            onChange={(on) => setDirect(on ? [...direct, service] : direct.filter((name) => name !== service))}
          />
        ))}
        {direct.length > 0 && <Toggle title="It may change them too" checked={write} onChange={setWrite} />}
      </Lines>
    </Section>
  )
}

export function SecretAccessPage() {
  const access = useCall(['secret-access'], (signal) => api.listSecretAccess({}, { signal }), { topics: [Topic.SECRETS, Topic.WORKLOADS] })
  return (
    <SecretsPage>
      <p className="text-muted max-w-[70ch] font-sans">Nodekeep hands the secrets over when a container starts. Only an app that can talk to OpenBao needs an access of its own.</p>
      <Load from={access}>
        {({ apps }) =>
          apps.length === 0 ? <Empty>You host no app yet.</Empty> : apps.map((access) => <AccessRow key={`${access.app} ${access.services.join()} ${access.canWrite}`} access={access} />)
        }
      </Load>
    </SecretsPage>
  )
}

export function SecretReadsPage() {
  const [problems, setProblems] = useState(false)
  const reads = useCall(['secret-reads'], (signal) => api.listSecretReads({}, { signal }), { topics: [Topic.SECRETS, Topic.RUNS], every: 60 })
  return (
    <SecretsPage>
      <Load from={reads}>
        {({ reads }) => (
          <Section title="Requests" note="The newest first" actions={<Button word="Only problems" pressed={problems} onClick={() => setProblems(!problems)} />}>
            <Table
              label="Requests"
              rows={reads.filter((read) => read.refused || !problems).map((read, index) => ({ ...read, index }))}
              rowKey={(read) => String(read.index)}
              empty={problems ? 'OpenBao has refused nothing.' : 'Nobody has read a secret yet.'}
              columns={[
                { title: 'Who', cell: (read) => nameOf(read.actor) },
                { title: 'Did', cell: (read) => read.action },
                { title: 'What', cell: (read) => <span className="break-all">{read.target}</span> },
                { title: 'When', cell: (read) => read.time && <span className="whitespace-nowrap">{when(read.time)}</span> },
                { title: 'From', wide: true, cell: (read) => read.address },
                { title: 'Result', cell: (read) => (read.refused ? <Status tone="critical">refused</Status> : <Status tone="good">done</Status>) },
              ]}
            />
          </Section>
        )}
      </Load>
    </SecretsPage>
  )
}

export function VaultPage() {
  const vault = useCall(['vault'], (signal) => api.getVault({}, { signal }), { topics: [Topic.SECRETS, Topic.WORKLOADS] })
  return (
    <SecretsPage>
      <Load from={vault}>
        {(vault) => (
          <Columns
            side={
              <Section title="OpenBao">
                <Facts
                  facts={[
                    ['State', vault.open ? <Status key="state" tone="good">open</Status> : <Status key="state" tone="critical">locked</Status>],
                    ['Version', vault.version || 'Not known'],
                    ['Holds', count(vault.secrets, 'secret')],
                    ['Reachable by', ['Nodekeep', ...vault.reachableBy].join(', ')],
                  ]}
                />
              </Section>
            }
          >
            {!vault.open && (
              <Note title="OpenBao is locked" action={<ChangeButton word="Restart" subject="OpenBao" change={{ case: 'restart', value: { workload: 'openbao', container: '' } }} />}>
                No app can get a secret. Nodekeep opens it when it starts again.
              </Note>
            )}
            <Section title="Recovery key">
              <div className="card flex flex-wrap items-center gap-x-6 gap-y-3 px-4 py-3.5">
                <p className="flex-1 basis-72 font-sans">It opens your backups on a new node. Keep it away from this one, for example in a password manager or on paper.</p>
                <ChangeButton word="Show value" subject="of the recovery key" change={{ case: 'showRecoveryKey', value: {} }} />
              </div>
            </Section>
            {vault.open && (
              <Section title="Access of Nodekeep">
                <div className="card flex flex-wrap items-center gap-x-6 gap-y-3 px-4 py-3.5">
                  <p className="flex-1 basis-72 font-sans">Nodekeep signs in to OpenBao with credentials in a file that only root can read. Renew them if somebody else may have seen it.</p>
                  <ChangeButton word="Renew" subject="the access of Nodekeep" change={{ case: 'renewAccess', value: {} }} />
                </div>
              </Section>
            )}
          </Columns>
        )}
      </Load>
    </SecretsPage>
  )
}

const ways = [
  { value: 'own', title: 'I have a value', text: 'Paste it once. After that nobody sees it without a passkey.' },
  { value: 'random', title: 'Nodekeep makes one', text: 'Long and random. Nobody has to see it.' },
  { value: 'file', title: 'Take many from an .env file', text: 'Each line becomes a secret. Nodekeep does not keep the file.' },
] as const

type Way = (typeof ways)[number]['value']

export function AddSecretPage() {
  const search = useSearch({ from: '/secrets/add' })
  const secrets = useSecrets()
  return (
    <Page title="Add secret" path={[{ title: 'Secrets', link: { to: '/secrets' } }]}>
      <Load from={secrets}>{({ owners }) => <AddSecret owners={owners} initial={search.path} name={search.name} />}</Load>
    </Page>
  )
}

function AddSecret({ owners, initial, name: asked }: { owners: SecretOwner[]; initial?: string; name?: string }) {
  const [path, setPath] = useState(initial ?? owners[0]?.path ?? '')
  const [name, setName] = useState(asked ?? '')
  const [way, setWay] = useState<Way>('own')
  const [value, setValue] = useState('')
  const [file, setFile] = useState('')
  const propose = usePropose()
  const fixed = owners.find((owner) => owner.path === path)?.only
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
        <SelectField title="Belongs to" value={path} onChange={setPath} options={owners.map((owner) => [owner.path, owner.title])} />
        {!fixed && chosen !== 'file' && <TextField title="Name" value={name} onChange={setName} placeholder="DB_PASSWORD" hint="As the app expects it" required />}
      </Fields>
      {!fixed && <Choice label="Value" options={[...ways]} value={way} onChange={setWay} />}
      {chosen === 'own' && (
        <Fields>
          <TextField title="Value" value={value} onChange={setValue} secret required />
        </Fields>
      )}
      {chosen === 'file' && (
        <div className="card flex flex-wrap items-center gap-4 px-4 py-3.5">
          <label className="flex-1 font-sans">
            <span className="block pb-2">File</span>
            <input type="file" onChange={(event) => void event.target.files?.[0]?.text().then(setFile)} />
          </label>
          {file && <p className="text-muted basis-full break-all">{many.map((entry) => entry.name).join(', ') || 'There is no line such as NAME=value in this file.'}</p>}
        </div>
      )}
      <div className="flex gap-3">
        <ButtonLink word="Cancel" to="/secrets" />
        <Button word="Save" submit disabled={!ready || propose.isPending} />
      </div>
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
                {secret.editable && <ChangeButton word="Remove" subject={secret.name} change={{ case: 'removeSecret', value: { path, name } }} />}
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
              {secret.editable && <NewValue secret={secret} />}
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
  const [way, setWay] = useState<'own' | 'random'>('own')
  const [value, setValue] = useState('')
  const navigate = useNavigate()
  const propose = usePropose()
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'setSecrets', value: { path: secret.path, values: [{ name: secret.name, value: way === 'random' ? '' : value }] } })
  }
  return (
    <Section title="New value">
      <form onSubmit={save} className="flex flex-col gap-4">
        {/* Nodekeep cannot make up what someone else gives out. */}
        {ofApp(secret) && <Choice label="New value" options={[ways[0], ways[1]]} value={way} onChange={setWay} />}
        {way === 'own' && (
          <Fields>
            <TextField title="Value" value={value} onChange={setValue} secret required />
          </Fields>
        )}
        <div className="flex gap-3">
          <Button word="Cancel" onClick={() => void navigate({ to: '/secrets' })} />
          <Button word="Save" submit disabled={(way === 'own' && !value) || propose.isPending} />
        </div>
      </form>
    </Section>
  )
}
