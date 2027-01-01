import { Link, Outlet, useSearch } from '@tanstack/react-router'
import { api, Topic, useCall } from '../api'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Secret, SecretOwner } from '../gen/nodekeep/v1/secret_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, Fields, SelectField, TextField } from '../ui/form'
import { when } from '../ui/format'
import { PanelForm } from '../ui/panel-form'
import { Columns, Facts, Load, Note, Page, Section, Status } from '../ui/parts'
import { type Column, Table } from '../ui/table'
import { useForm } from '../ui/propose'
import { parseEnv } from './env-file'
import { useSecrets } from './use-secrets'

const ofApp = (secret: Pick<Secret, 'path'>) => secret.path.startsWith('apps/')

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
    apps && { title: 'Used by', rank: 3, cell: (secret) => secret.containers.join(', ') || <span className="text-bone-3">nobody</span> },
    apps && {
      title: 'In use',
      cell: (secret) => {
        if (secret.containers.length === 0) return ''
        return secret.outdatedContainers.length > 0 ? <Status mark="look">old value</Status> : <Status mark="good">current</Status>
      },
    },
    { title: 'Changed', rank: 3, cell: (secret) => secret.changeTime && <span className="whitespace-nowrap">{when(secret.changeTime)}</span> },
    {
      title: '',
      cell: (secret) =>
        secret.editable && (
          <Actions>
            <ChangeButton word="Remove" subject={`${secret.name} of ${secret.owner}`} change={{ case: 'removeSecret', value: { path: secret.path, name: secret.name } }} />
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
    <Page title="Secrets" text="Nodekeep keeps them in OpenBao, and hands them over when a container starts." actions={<ButtonLink word="Add secret" to="/secrets/add" resetScroll={false} />}>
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
      <Outlet />
    </Page>
  )
}

const ways = [
  { value: 'own', title: 'I have a value', text: 'Paste it once. After that, the history lists everyone who sees it.' },
  { value: 'random', title: 'Nodekeep makes one', text: 'Long and random. Nobody has to see it.' },
  { value: 'file', title: 'Take many from an .env file', text: 'Each line becomes a secret. Nodekeep does not keep the file.' },
] as const

type Way = (typeof ways)[number]['value']

export function AddSecret() {
  const { path, name } = useSearch({ from: '/secrets/add' })
  const secrets = useSecrets().data
  return secrets && <SecretForm key={`${path} ${name}`} owners={secrets.owners} initial={path} name={name} />
}

function SecretForm({ owners, initial, name: asked }: { owners: SecretOwner[]; initial?: string; name?: string }) {
  const { draft, change, savedBy, failed } = useDraft('secret', { path: initial, name: asked ?? '', way: 'own' as Way, value: '', file: '' })
  const { name, way, value, file } = draft
  const form = useForm({ to: '/secrets' }, { savedBy, failed }, 'Add secret')
  // The list can still change, and the form shows the first of it.
  const owner = owners.find(({ path }) => path === draft.path) ?? owners[0]
  const path = owner?.path ?? ''
  const fixed = owner?.only
  const chosen: Way = fixed ? 'own' : way
  const many = parseEnv(file)
  const values = chosen === 'file' ? many : [{ name: fixed || name.trim(), value: chosen === 'random' ? '' : value }]
  const ready = values.length > 0 && values.every((entry) => entry.name) && (chosen !== 'own' || value !== '')
  return (
    <PanelForm title="Add secret" form={form} disabled={!ready} onSubmit={() => form.propose.mutate({ case: 'setSecrets', value: { path, values } })}>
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
    </PanelForm>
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
            about={{ kind: SubjectKind.SECRETS, name: path }}
            text={secret.description || `Of ${secret.owner}`}
            actions={
              <>
                {secret.editable && <ButtonLink word="Change" label={`Change ${secret.name}`} to="/secrets/edit/value" search={{ path, name }} resetScroll={false} />}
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
            <Outlet />
          </Page>
        )
      }
    </Load>
  )
}

/** Gives a secret another value. */
export function NewValue() {
  const { path, name } = useSearch({ from: '/secrets/edit/value' })
  const { draft, change, savedBy, failed } = useDraft('value', { way: 'own' as 'own' | 'random', value: '' })
  const { way, value } = draft
  const form = useForm({ to: '/secrets/edit', search: { path, name } }, { savedBy, failed })
  const save = () => form.propose.mutate({ case: 'setSecrets', value: { path, values: [{ name, value: way === 'random' ? '' : value }] } })
  return (
    <PanelForm title={`Change ${name}`} form={form} disabled={way === 'own' && !value} onSubmit={save}>
      {/* Nodekeep cannot make up what someone else gives out. */}
      {ofApp({ path }) && <Choice label="New value" options={[ways[0], ways[1]]} value={way} onChange={(way) => change({ way })} />}
      {way === 'own' && <TextField title="New value" value={value} onChange={(value) => change({ value })} secret required />}
    </PanelForm>
  )
}
