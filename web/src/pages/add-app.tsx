import { type FormEvent, useState } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { api, messageOf, Topic, useCall } from '../api'
import type { App, DraftAppResponse, Repository } from '../gen/nodekeep/v1/app_pb'
import { Access } from '../gen/nodekeep/v1/route_pb'
import { Button, ButtonLink } from '../ui/action'
import { Choice, CodeField, Fields, SelectField, TextField, Toggle } from '../ui/form'
import { when } from '../ui/format'
import { Load, Note, Page, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { Findings } from './compose-check'
import { accessOptions } from './routes'
import { useComposition } from './use-composition'

type Source = { case: 'repository' | 'image' | 'compose'; value: string }

export function AddAppPage() {
  const { container } = useSearch({ from: '/add-app' })
  return container ? <TakeOver container={container} /> : <New />
}

/** Makes an app of a container that nobody manages. */
function TakeOver({ container }: { container: string }) {
  const navigate = useNavigate()
  // The user edits the proposal, so it must not change on its own.
  const draft = useQuery({ queryKey: ['take-over', container], queryFn: ({ signal }) => api.draftApp({ source: { case: 'container', value: container } }, { signal }), staleTime: Infinity, gcTime: 0 })
  if (draft.data?.app) return <SetUpApp app={draft.data.app} draft={draft.data} takeOver={container} onBack={() => void navigate({ to: '/docker/unmanaged' })} />
  return (
    <Page title={`Take over ${container}`} path={[{ title: 'Docker', link: { to: '/docker/unmanaged' } }]}>
      <Load from={draft}>{() => null}</Load>
    </Page>
  )
}

function New() {
  const draft = useMutation({ mutationFn: (source: Source) => api.draftApp({ source }) })
  const app = draft.data?.app
  if (app && draft.data) return <SetUpApp app={app} draft={draft.data} onBack={() => draft.reset()} />
  return (
    <Page title="Add app" path={[{ title: 'Apps', link: { to: '/apps' } }]} text="Choose what you want to run. Nothing starts before you confirm it.">
      {draft.error && <Note title="This cannot be used">{messageOf(draft.error)}</Note>}
      <Choose onChoose={(source) => draft.mutate(source)} busy={draft.isPending} />
    </Page>
  )
}

const kinds = [
  { value: 'repository', title: 'A repository on GitHub', text: 'Your own app, private or public.' },
  { value: 'image', title: 'An image', text: 'Software of others, such as ghcr.io/example/links:1.0.0.' },
  { value: 'compose', title: 'A Compose file', text: 'If you already have one.' },
] as const

function Choose({ onChoose, busy }: { onChoose: (source: Source) => void; busy: boolean }) {
  const [kind, setKind] = useState<Source['case']>('repository')
  const [value, setValue] = useState<Record<Source['case'], string>>({ repository: '', image: '', compose: '' })
  const set = (text: string) => setValue({ ...value, [kind]: text })
  const send = (event: FormEvent) => {
    event.preventDefault()
    onChoose({ case: kind, value: value[kind] })
  }
  return (
    <>
      <Choice label="What to run" options={[...kinds]} value={kind} onChange={setKind} />
      {kind === 'repository' && <GitHub />}
      <form onSubmit={send} className="flex flex-col gap-5">
        {kind === 'repository' && <Repositories value={value.repository} onChange={set} />}
        {kind === 'image' && (
          <Fields>
            <TextField title="Image" value={value.image} onChange={set} placeholder="ghcr.io/example/links:1.0.0" required />
          </Fields>
        )}
        {kind === 'compose' && (
          <Section title="compose.yaml" actions={<FileButton onText={set} />}>
            <CodeField label="compose.yaml" value={value.compose} onChange={set} />
          </Section>
        )}
        <div className="flex gap-3">
          <ButtonLink word="Cancel" to="/apps" />
          <Button word="Continue" submit disabled={!value[kind].trim() || busy} />
        </div>
      </form>
    </>
  )
}

function FileButton({ onText }: { onText: (text: string) => void }) {
  return (
    <label className="font-sans">
      <span className="sr-only">Choose file</span>
      <input type="file" accept=".yaml,.yml" onChange={(event) => void event.target.files?.[0]?.text().then(onText)} />
    </label>
  )
}

const useRepositories = () => useCall(['repositories'], (signal) => api.listRepositories({}, { signal }), { topics: [Topic.SECRETS] })

/** Asks for access to GitHub, if there is none. Public repositories work without it. */
function GitHub() {
  const repositories = useRepositories()
  const [tokens, setTokens] = useState({ TOKEN: '', PACKAGES_TOKEN: '' })
  const values = Object.entries(tokens).flatMap(([name, value]) => (value.trim() ? [{ name, value: value.trim() }] : []))
  const propose = usePropose()
  if (repositories.data?.connected !== false) return null
  return (
    <form
      onSubmit={(event) => {
        event.preventDefault()
        propose.mutate({ case: 'setSecrets', value: { path: 'platform/github', values } })
      }}
      className="card flex flex-col items-start gap-4 px-4 py-4"
    >
      <Fields>
        <TextField
          title="Token for private repositories"
          secret
          value={tokens.TOKEN}
          onChange={(TOKEN) => setTokens({ ...tokens, TOKEN })}
          hint={
            <>
              Create a fine-grained token that can only read the contents of the repositories you want to run.{' '}
              <a href="https://github.com/settings/personal-access-tokens/new" target="_blank" rel="noreferrer" className="link">
                Create it on GitHub
              </a>
            </>
          }
        />
        <TextField
          title="Token for private images"
          secret
          value={tokens.PACKAGES_TOKEN}
          onChange={(PACKAGES_TOKEN) => setTokens({ ...tokens, PACKAGES_TOKEN })}
          hint={
            <>
              Only if your images on ghcr.io are private. GitHub needs a classic token for them, with the scope read:packages alone.{' '}
              <a href="https://github.com/settings/tokens/new?scopes=read:packages&description=Nodekeep" target="_blank" rel="noreferrer" className="link">
                Create it on GitHub
              </a>
            </>
          }
        />
      </Fields>
      <Button word="Connect GitHub" submit disabled={!tokens.TOKEN || propose.isPending} />
    </form>
  )
}

function Repositories({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  const repositories = useRepositories()
  const about = (repository: Repository) => [repository.private ? 'Private' : 'Public', repository.pushTime && `changed ${when(repository.pushTime)}`].filter(Boolean).join(', ')
  return (
    <>
      <Fields>
        <TextField title="Repository" value={value} onChange={onChange} placeholder="example/photos" hint="Name or address. You can also pick one below." />
      </Fields>
      <Load from={repositories}>
        {({ connected, repositories }) => {
          const found = repositories.filter((repository) => value === repository.name || repository.name.toLowerCase().includes(value.toLowerCase()))
          if (!connected || found.length === 0) return null
          return (
            <Section title="Your repositories">
              <Choice
                label="Your repositories"
                options={found.map((repository) => ({ value: repository.name, title: repository.name, text: repository.description, note: about(repository) }))}
                value={value}
                onChange={onChange}
              />
            </Section>
          )
        }}
      </Load>
    </>
  )
}

function SetUpApp({ app, draft, takeOver, onBack }: { app: App; draft: DraftAppResponse; takeOver?: string; onBack: () => void }) {
  const suggested = app.routes[0]
  const [title, setTitle] = useState(app.title)
  const [compose, setCompose] = useState(app.compose)
  const [values, setValues] = useState<Record<string, string>>({})
  const [address, setAddress] = useState(suggested !== undefined)
  const [route, setRoute] = useState({ host: suggested?.host ?? '', container: suggested?.container ?? '', port: String(suggested?.port ?? ''), access: suggested?.access ?? Access.GROUPS, groups: suggested?.groups.join(', ') ?? '', internet: false })
  const [keepPorts, setKeepPorts] = useState(false)
  const propose = usePropose()
  const navigate = useNavigate()
  const composition = useComposition(app.name, compose, app)
  const found = composition.data
  // Only the draft knows the values of a container that the app replaces.
  const known = app.composition?.variables.filter((variable) => variable.hasValue).map(({ name }) => name) ?? []
  const missing = found?.variables.filter((variable) => !variable.hasValue && !known.includes(variable.name)) ?? []
  const opens = found?.services.flatMap((service) => service.publishedPorts) ?? []
  const change = (part: Partial<typeof route>) => setRoute({ ...route, ...part })
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({
      case: 'addApp',
      value: {
        name: app.name,
        title,
        source: app.source,
        compose,
        values: missing.map(({ name }) => ({ name, value: values[name] ?? '' })),
        keepPorts,
        takeOver,
        route: address
          ? {
              host: route.host,
              app: app.name,
              container: route.container,
              port: Number(route.port),
              access: route.access,
              groups: route.access === Access.GROUPS ? route.groups.split(',').map((group) => group.trim()).filter(Boolean) : [],
              internet: route.internet,
            }
          : undefined,
      },
    })
  }
  return (
    <Page title={`Set up ${app.title}`} path={[{ title: 'Apps', link: { to: '/apps' } }]} text={app.source && `From ${app.source.repository} on GitHub`}>
      <form onSubmit={save} className="flex flex-col gap-6">
        {draft.replaces.length > 0 && (
          <Note tone="calm" title={`The app takes the place of ${draft.replaces.join(', ')}`}>
            It uses the same volumes. If it does not work, Nodekeep starts the old {draft.replaces.length > 1 ? 'containers' : 'container'} again.
          </Note>
        )}
        {draft.workflow && (
          <Note tone="high" title="The repository has no image yet">
            <p>Add this file as .github/workflows/image.yaml to the repository, and publish a release. GitHub then builds the image, and you can add the app. A private image also needs the token for private images, under Secrets.</p>
            <pre tabIndex={0} aria-label="Workflow" className="border-line bg-log mt-3 max-h-80 overflow-auto rounded-md border p-3 font-mono text-xs">
              {draft.workflow}
            </pre>
          </Note>
        )}
        <Section title="Basics">
          <Fields>
            <TextField title="Name" value={title} onChange={setTitle} required />
          </Fields>
        </Section>
        {missing.length > 0 && (
          <Section title="Secrets it asks for" note="Leave one empty, and Nodekeep makes a random value">
            <Fields>
              {missing.map(({ name }) => (
                <TextField key={name} title={name} secret value={values[name] ?? ''} onChange={(value) => setValues({ ...values, [name]: value })} />
              ))}
            </Fields>
          </Section>
        )}
        <Section title="Address">
          <div className="card">
            <Toggle title="People open it in the browser" text="Nodekeep creates the address and its certificate." checked={address} onChange={setAddress} />
          </div>
          {address && (
            <>
              <Fields>
                <TextField title="Address" value={route.host} onChange={(host) => change({ host })} required />
                <SelectField
                  title="Container"
                  value={route.container}
                  onChange={(container) => change({ container, port: String(found?.services.find((service) => service.container === container)?.ports[0] ?? route.port) })}
                  options={(found?.services ?? []).map((service) => [service.container, service.container])}
                />
                <TextField title="Port in the container" numeric value={route.port} onChange={(port) => change({ port: port.replace(/\D/g, '') })} required />
                <SelectField title="Who can open it" value={String(route.access)} onChange={(access) => change({ access: Number(access) as Access })} options={accessOptions} />
                {route.access === Access.GROUPS && <TextField title="Groups" value={route.groups} onChange={(groups) => change({ groups })} hint="Separate several with a comma" required />}
              </Fields>
              <div className="card">
                <Toggle title="Reachable from the internet" text="Otherwise only from your home network." checked={route.internet} onChange={(internet) => change({ internet })} />
              </div>
            </>
          )}
        </Section>
        {opens.length > 0 && (
          <Section title="Ports of the node">
            <div className="card">
              <Toggle
                title={`Let it open ${opens.join(', ')} on the node`}
                text="Not needed for the browser. Whoever uses these ports gets past the sign-in."
                checked={keepPorts}
                onChange={setKeepPorts}
              />
            </div>
          </Section>
        )}
        <Section title="compose.yaml" note="You can change it before the first start">
          <div className="grid items-start gap-6 md:grid-cols-[7fr_4fr]">
            <CodeField label="compose.yaml" value={compose} onChange={setCompose} />
            <div className="flex min-w-0 flex-col gap-6">{found && <Findings composition={found} missing={false} />}</div>
          </div>
        </Section>
        <div className="flex gap-3">
          <Button word="Cancel" onClick={() => void navigate({ to: '/apps' })} />
          <Button word="Back" onClick={onBack} />
          <Button word="Save" submit disabled={!found || found.error !== '' || propose.isPending} />
        </div>
      </form>
    </Page>
  )
}
