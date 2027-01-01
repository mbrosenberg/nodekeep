import { useParams } from '@tanstack/react-router'
import type { App, AppService } from '../gen/nodekeep/v1/app_pb'
import type { Workload } from '../gen/nodekeep/v1/workload_pb'
import { useDraft } from '../ui/draft'
import { Choice, TextField } from '../ui/form'
import { PanelForm } from '../ui/panel-form'
import { useForm } from '../ui/propose'
import { GitHubAccess, Repositories } from './github'
import { mainFirst } from './app-row'
import { useApp } from './use-app'
import { useWorkloads } from './use-workloads'

const megabyte = 1024 * 1024

interface Draft {
  memory: string
  settings: Record<string, string>
}

const draftOf = (service: AppService): Draft => ({
  memory: service.memoryLimitBytes > 0n ? String(Math.round(Number(service.memoryLimitBytes) / megabyte)) : '',
  settings: Object.fromEntries(service.settings.map(({ name, value }) => [name, value])),
})

const parentOf = (name: string) => ({ to: '/apps/$name/settings', params: { name } }) as const

/** The values of an app that are no secrets, for all of its containers. */
export function ChangeValues() {
  const { name } = useParams({ from: '/apps/$name/settings/values' })
  const app = useApp(name).data
  const workload = useWorkloads().data?.apps.find((app) => app.name === name)
  // After a change by somebody else, the form begins with the new version.
  return app && <ValuesForm key={app.version} app={app} workload={workload} />
}

function ValuesForm({ app, workload }: { app: App; workload?: Workload }) {
  const services = mainFirst(app.composition?.services ?? [], workload, ({ container }) => container)
  // Each draft has all settings of its service, so it must not reach another version.
  const { draft: drafts, change, savedBy, failed } = useDraft<Record<string, Draft | undefined>>(`settings of version ${app.version}`, {})
  const form = useForm(parentOf(app.name), { savedBy, failed })
  const edit = (service: AppService, part: Partial<Draft>) => change({ [service.name]: { ...(drafts[service.name] ?? draftOf(service)), ...part } })
  const changed = services.flatMap((service) => {
    const [before, after] = [draftOf(service), drafts[service.name] ?? draftOf(service)]
    const settings = service.settings.filter(({ name, value }) => after.settings[name] !== value).map(({ name }) => ({ name, value: after.settings[name] ?? '' }))
    const memory = after.memory !== before.memory
    if (!memory && settings.length === 0) return []
    return [{ service: service.name, memoryLimitBytes: memory ? BigInt(Math.round(Number(after.memory) || 0) * megabyte) : undefined, settings }]
  })
  return (
    <PanelForm title={`Values of ${app.title}`} form={form} disabled={changed.length === 0} onSubmit={() => form.propose.mutate({ case: 'configureApp', value: { name: app.name, version: app.version, services: changed } })}>
      {services.map((service) => {
        const draft = drafts[service.name] ?? draftOf(service)
        return (
          <fieldset key={service.name} className="flex flex-col gap-4">
            <legend className="type-heading mb-3">{service.container}</legend>
            <TextField title="Memory limit in MB" numeric value={draft.memory} onChange={(memory) => edit(service, { memory: memory.replace(/\D/g, '') })} hint={draft.memory === '' ? 'No limit' : undefined} />
            {service.settings.map(({ name }) => (
              <TextField key={name} title={name} value={draft.settings[name] ?? ''} onChange={(value) => edit(service, { settings: { ...draft.settings, [name]: value } })} />
            ))}
          </fieldset>
        )
      })}
      <p className="type-small text-bone-3">The containers start again with the new values.</p>
    </PanelForm>
  )
}

const ways = [
  { value: 'repository', title: 'A repository on GitHub', text: 'Nodekeep says when its compose.yaml has changed there.' },
  { value: 'none', title: 'None', text: 'The app has only the compose.yaml that is saved here.' },
] as const

/** Where the compose.yaml of an app comes from. */
export function ChangeSource() {
  const { name } = useParams({ from: '/apps/$name/settings/source' })
  const app = useApp(name).data
  return app && <SourceForm app={app} />
}

function SourceForm({ app: { name, title, source } }: { app: App }) {
  const start = source?.repository ?? ''
  const { draft, change, savedBy, failed } = useDraft('source', { way: (start ? 'repository' : 'none') as 'repository' | 'none', repository: start })
  const form = useForm(parentOf(name), { savedBy, failed })
  const wanted = draft.way === 'none' ? '' : draft.repository.trim()
  return (
    <PanelForm title={`Source of ${title}`} form={form} disabled={wanted === start || (draft.way === 'repository' && !wanted)} onSubmit={() => form.propose.mutate({ case: 'setAppSource', value: { name, repository: wanted } })}>
      <Choice label="Source" options={[...ways]} value={draft.way} onChange={(way) => change({ way })} />
      {draft.way === 'repository' && (
        <>
          <Repositories value={draft.repository} onChange={(repository) => change({ repository })} />
          <GitHubAccess needs={['repositories']} />
        </>
      )}
      <p className="type-small text-bone-3">{title} goes on with its own file until you save another one.</p>
    </PanelForm>
  )
}
