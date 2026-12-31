import type { FormEvent } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { useSearch } from '@tanstack/react-router'
import { api } from '../api'
import type { App, DraftAppResponse } from '../gen/nodekeep/v1/app_pb'
import { Button } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, CodeField, Fields, TextField, Toggle } from '../ui/form'
import { Load, Note, Page, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { useLeave } from '../ui/way-back'
import { AccessFields } from './access-fields'
import { callbacksIn } from './callbacks'
import { Findings } from './compose-check'
import { GitHubAccess, Repositories, type TokenKind } from './github'
import { KnownApps } from './known-apps'
import { RouteFields } from './route-fields'
import { draftOf, routeOf, withContainer } from './routes'
import { CallbacksField } from './sign-on'
import { useComposition } from './use-composition'

type Kind = 'template' | 'repository' | 'image' | 'compose'

interface Chosen extends Record<Kind, string> {
  kind: Kind
  /** What Nodekeep makes of the source. */
  proposal?: DraftAppResponse
}

export function AddAppPage() {
  const { container } = useSearch({ from: '/add-app' })
  return container ? <TakeOver container={container} /> : <New />
}

/** Makes an app of a container that nobody manages. */
function TakeOver({ container }: { container: string }) {
  const back = useLeave({ to: '/docker/unmanaged' })
  // The user edits the proposal, so it must not change on its own.
  const draft = useQuery({ queryKey: ['take-over', container], queryFn: ({ signal }) => api.draftApp({ source: { case: 'container', value: container } }, { signal }), staleTime: Infinity, gcTime: 0 })
  if (draft.data?.app) return <SetUpApp key={container} app={draft.data.app} draft={draft.data} takeOver={container} onBack={back} />
  return (
    <Page title={`Take over ${container}`} path={[{ title: 'Docker', link: { to: '/docker/unmanaged' } }]}>
      <Load from={draft}>{() => null}</Load>
    </Page>
  )
}

function New() {
  const { draft: chosen, change, savedBy } = useDraft<Chosen>('source', { kind: 'template', template: '', repository: '', image: '', compose: '' })
  const { kind, proposal } = chosen
  const draft = useMutation({ mutationFn: () => api.draftApp({ source: { case: kind, value: chosen[kind] } }) })
  if (proposal?.app) return <SetUpApp app={proposal.app} draft={proposal} template={kind === 'template' ? chosen.template : undefined} savedBy={savedBy} onBack={() => change({ proposal: undefined })} />
  return (
    <Page title="Add app" path={[{ title: 'Apps', link: { to: '/apps' } }]} text="Choose what you want to run. Nothing starts before you press Save.">
      <Choose
        chosen={chosen}
        onChange={change}
        onSwitch={draft.reset}
        onContinue={() => draft.mutate(undefined, { onSuccess: (proposal) => change({ proposal }) })}
        busy={draft.isPending}
        error={draft.error}
      />
    </Page>
  )
}

const kinds = [
  { value: 'template', title: 'A known app', text: 'Popular software that works at once, such as Immich or Nextcloud.' },
  { value: 'repository', title: 'A repository on GitHub', text: 'Your own app, private or public.' },
  { value: 'image', title: 'An image', text: 'Software of others, such as ghcr.io/example/links:1.0.0.' },
  { value: 'compose', title: 'A Compose file', text: 'If you already have one.' },
] as const

interface ChooseProps {
  chosen: Chosen
  onChange: (part: Partial<Chosen>) => void
  /** Forgets the answer for another source, also one that is still on its way. */
  onSwitch: () => void
  onContinue: () => void
  busy: boolean
  error: unknown
}

/** The tokens that can help if a source cannot be read. Only GitHub gives them out. */
function tokensFor(kind: Kind, value: string): TokenKind[] {
  if (kind === 'repository') return ['repositories', 'images']
  const image = value.trim()
  // The name can still be on its way to one of GitHub.
  return kind === 'image' && (image.startsWith('ghcr.io/') || 'ghcr.io/'.startsWith(image)) ? ['images'] : []
}

function Choose({ chosen, onChange, onSwitch, onContinue, busy, error }: ChooseProps) {
  const cancel = useLeave({ to: '/apps' })
  const { kind, template, repository, image, compose } = chosen
  const change = (part: Partial<Chosen>) => {
    onChange(part)
    onSwitch()
  }
  const send = (event: FormEvent) => {
    event.preventDefault()
    onContinue()
  }
  return (
    <>
      <Choice label="What to run" options={[...kinds]} value={kind} onChange={(kind) => change({ kind })} />
      <form onSubmit={send} className="flex flex-col gap-5">
        {kind === 'template' && <KnownApps value={template} onChange={(template) => change({ template })} />}
        {kind === 'repository' && <Repositories value={repository} onChange={(repository) => onChange({ repository })} />}
        {kind === 'image' && (
          <Fields>
            <TextField title="Image" value={image} onChange={(image) => onChange({ image })} placeholder="ghcr.io/example/links:1.0.0" required />
          </Fields>
        )}
        {kind === 'compose' && (
          <Section title="compose.yaml" actions={<FileButton onText={(compose) => onChange({ compose })} />}>
            <CodeField label="compose.yaml" value={compose} onChange={(compose) => onChange({ compose })} />
          </Section>
        )}
        <div className="flex gap-3">
          <Button word="Cancel" onClick={cancel} />
          <Button word="Continue" submit disabled={!chosen[kind].trim() || busy} />
        </div>
      </form>
      <GitHubAccess needs={tokensFor(kind, chosen[kind])} error={error} />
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

interface SetUpAppProps {
  app: App
  draft: DraftAppResponse
  /** Name of the known app that it is. */
  template?: string
  takeOver?: string
  /** Says which run saves what somebody has chosen before. */
  savedBy?: (run: string) => void
  onBack: () => void
}

function SetUpApp({ app, draft, template, takeOver, savedBy: chosenBy, onBack }: SetUpAppProps) {
  const suggested = app.routes[0]
  // The changes belong to this proposal, and not to that for another source.
  const { draft: changed, change, savedBy } = useDraft(`set up ${app.name} ${app.compose}`, {
    title: app.title,
    compose: app.compose,
    values: {} as Record<string, string>,
    callbackText: app.signOn?.callbacks.join('\n') ?? '',
    address: suggested !== undefined,
    route: { ...draftOf(suggested), internet: false },
    keepPorts: false,
  })
  const { title, compose, values, callbackText, address, route, keepPorts } = changed
  const propose = usePropose({ to: { to: '/apps/$name', params: { name: app.name } } }, (run) => {
    savedBy(run)
    chosenBy?.(run)
  })
  const cancel = useLeave({ to: '/apps' })
  const composition = useComposition(app.name, compose, app)
  const found = composition.data
  // The draft may know no container, and the user can rename one in the file.
  const shown = withContainer(route, found?.services ?? [])
  // Only the draft knows the values of a container that the app replaces, and what Nodekeep makes itself.
  const known = app.composition?.variables.filter((variable) => variable.hasValue).map(({ name }) => name) ?? []
  const missing = found?.variables.filter((variable) => !variable.hasValue && !known.includes(variable.name)) ?? []
  // Some known apps take the values in their own settings only.
  const signsIn = app.signOn !== undefined || missing.some(({ signOn }) => signOn)
  const callbacks = signsIn && address ? callbacksIn(callbackText) : []
  // With a callback, Nodekeep knows the values of the single sign-on.
  const asked = missing.filter(({ signOn }) => callbacks.length === 0 || !signOn)
  const opens = found?.services.flatMap((service) => service.publishedPorts) ?? []
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({
      case: 'addApp',
      value: {
        name: app.name,
        title,
        source: app.source,
        compose,
        values: asked.map(({ name }) => ({ name, value: values[name] ?? '' })),
        callbacks,
        keepPorts,
        template,
        takeOver,
        route: address ? routeOf(shown, app.name) : undefined,
      },
    })
  }
  return (
    <Page title={`Set up ${app.title}`} path={[{ title: 'Apps', link: { to: '/apps' } }]} text={draft.limits || (app.source && `From ${app.source.repository} on GitHub`)}>
      {draft.workflow && (
        <>
          <Note tone="high" title="The repository has no image yet">
            <p>Add this file as .github/workflows/image.yaml to the repository, and publish a release. GitHub then builds the image, and you can add the app. A private image also needs the token for private images.</p>
            <pre tabIndex={0} aria-label="Workflow" className="border-line bg-log mt-3 max-h-80 overflow-auto rounded-md border p-3 font-mono text-xs">
              {draft.workflow}
            </pre>
          </Note>
          <GitHubAccess needs={['images']} />
        </>
      )}
      <form onSubmit={save} className="flex flex-col gap-6">
        {draft.replaces.length > 0 && (
          <Note tone="calm" title={`The app takes the place of ${draft.replaces.join(', ')}`}>
            It uses the same volumes. If it does not work, Nodekeep starts the old {draft.replaces.length > 1 ? 'containers' : 'container'} again.
          </Note>
        )}
        <Section title="Basics">
          <Fields>
            <TextField title="Name" value={title} onChange={(title) => change({ title })} required />
          </Fields>
        </Section>
        {signsIn && address && (
          <Section title="Single sign-on" note="People sign in to the app with their account of Nodekeep">
            <CallbacksField value={callbackText} onChange={(callbackText) => change({ callbackText })} />
          </Section>
        )}
        {asked.length > 0 && (
          <Section title="Secrets it asks for" note="Leave one empty, and Nodekeep makes a random value">
            <Fields>
              {asked.map(({ name, signOn }) => (
                <TextField key={name} title={name} secret required={signOn} value={values[name] ?? ''} onChange={(value) => change({ values: { ...values, [name]: value } })} />
              ))}
            </Fields>
          </Section>
        )}
        <Section title="Address">
          <div className="card">
            <Toggle title="People open it in the browser" text="Nodekeep creates the address and its certificate." checked={address} onChange={(address) => change({ address })} />
          </div>
          {address && <RouteFields route={shown} onChange={(route) => change({ route })} services={found?.services ?? []} />}
        </Section>
        {address && (
          <Section title="Who can open it">
            <AccessFields route={shown} onChange={(route) => change({ route })} signOn={callbacks.length > 0} />
          </Section>
        )}
        {opens.length > 0 && (
          <Section title="Ports of the node">
            <div className="card">
              <Toggle
                title={`Let it open ${opens.join(', ')} on the node`}
                text="Not needed for the browser. Whoever uses these ports gets past the sign-in."
                checked={keepPorts}
                onChange={(keepPorts) => change({ keepPorts })}
              />
            </div>
          </Section>
        )}
        <Section title="compose.yaml" note="You can change it before the first start">
          <div className="grid items-start gap-6 md:grid-cols-[7fr_4fr]">
            <CodeField label="compose.yaml" value={compose} onChange={(compose) => change({ compose })} />
            <div className="flex min-w-0 flex-col gap-6">{found && <Findings composition={found} missing={false} />}</div>
          </div>
        </Section>
        <div className="flex gap-3">
          <Button word="Cancel" onClick={cancel} />
          <Button word="Back" onClick={onBack} />
          <Button word="Save" submit disabled={!found || found.error !== '' || propose.isPending} />
        </div>
      </form>
    </Page>
  )
}
