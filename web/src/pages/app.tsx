import { Link, useParams } from '@tanstack/react-router'
import { type FormEvent, type ReactNode, useState } from 'react'
import { api, Topic, useCall } from '../api'
import type { App, AppService } from '../gen/nodekeep/v1/app_pb'
import type { Container, Workload } from '../gen/nodekeep/v1/workload_pb'
import { Actions, Button, ButtonLink, ChangeButton, ServerLink } from '../ui/action'
import { ContainerLog } from '../ui/container-log'
import { Fields, TextField, Toggle } from '../ui/form'
import { bytes, count, nameOf, when } from '../ui/format'
import { Columns, Difference, Facts, Lines, Load, Note, Page, Section, Status, Table, Tabs } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { runs, stateOf, stateOfAll } from './container-state'
import { accessOf, addressOf } from './routes'
import { useWorkloads } from './use-workloads'

const useApp = (name: string) =>
  useCall(
    ['app', name],
    async (signal) => {
      const { app } = await api.getApp({ name }, { signal })
      if (!app) throw new Error('There is no such app')
      return app
    },
    { topics: [Topic.WORKLOADS] },
  )

interface Shown {
  app: App
  workload?: Workload
}

function AppPage({ children }: { children: (shown: Shown) => ReactNode }) {
  const { name } = useParams({ strict: false }) as { name: string }
  const app = useApp(name)
  const workload = useWorkloads().data?.apps.find((app) => app.name === name)
  return (
    <Load from={app}>
      {(app) => {
        const state = workload && stateOfAll(workload.containers)
        const target = { workload: name, container: '' }
        const route = app.routes[0]
        return (
          <Page
            title={app.title}
            path={[{ title: 'Apps', link: { to: '/apps' } }]}
            status={state && <Status tone={state.tone}>{state.text}</Status>}
            text={route?.host}
            actions={
              <>
                {workload?.containers.some(runs) && <ChangeButton word="Restart" subject={app.title} change={{ case: 'restart', value: target }} />}
                {workload?.containers.some(runs) && <ChangeButton word="Stop" subject={app.title} change={{ case: 'stop', value: target }} />}
                {workload && !workload.containers.every(runs) && <ChangeButton word="Start" subject={app.title} change={{ case: 'start', value: target }} />}
                {route && <ServerLink word="Open" href={addressOf(route.host)} label={`Open ${app.title}`} away />}
              </>
            }
          >
            <Tabs
              label={app.title}
              tabs={[
                { title: 'Overview', link: { to: '/apps/$name', params: { name } } },
                { title: 'Configuration', link: { to: '/apps/$name/configuration', params: { name } } },
                { title: 'Logs', link: { to: '/apps/$name/logs', params: { name } } },
                { title: 'Versions', link: { to: '/apps/$name/versions', params: { name } } },
              ]}
            />
            {children({ app, workload })}
          </Page>
        )
      }}
    </Load>
  )
}

function Containers({ workload }: { workload: Workload }) {
  return (
    <Table<Container>
      label="Containers"
      rows={workload.containers}
      rowKey={(container) => container.name}
      empty="Its containers are gone. Start it again with a change in its configuration."
      columns={[
        {
          title: 'Container',
          cell: (container) => (
            <>
              <Link to="/containers/$name" params={{ name: container.name }} className="link">
                {container.name}
              </Link>
              <span className="text-muted block break-all">{container.image}</span>
            </>
          ),
        },
        { title: 'State', cell: (container) => <Status tone={stateOf(container).tone}>{stateOf(container).text}</Status> },
        {
          title: 'Memory',
          wide: true,
          cell: (container) => (container.memoryBytes ? `${bytes(container.memoryBytes)}${container.memoryLimitBytes ? ` of ${bytes(container.memoryLimitBytes)}` : ''}` : ''),
        },
        {
          title: '',
          cell: (container) => {
            const target = { workload: workload.name, container: container.name }
            return (
              <Actions>
                {runs(container) ? (
                  <>
                    <ChangeButton compact word="Restart" subject={container.name} change={{ case: 'restart', value: target }} />
                    <ChangeButton compact word="Stop" subject={container.name} change={{ case: 'stop', value: target }} />
                  </>
                ) : (
                  <ChangeButton compact word="Start" subject={container.name} change={{ case: 'start', value: target }} />
                )}
              </Actions>
            )
          },
        },
      ]}
    />
  )
}

function secretsOf(app: App): ReactNode {
  const names = app.composition?.variables.filter((variable) => variable.hasValue).map((variable) => variable.name) ?? []
  if (names.length === 0) return 'None'
  return (
    <Link to="/secrets" className="link">
      {names.join(', ')}
    </Link>
  )
}

export function AppOverviewPage() {
  return (
    <AppPage>
      {({ app, workload }) => (
        <Columns
          side={
            <Section title="About">
              <Facts
                facts={[
                  ['Address', app.routes.length > 0 ? app.routes.map((route) => <span key={route.host} className="block">{route.host}</span>) : 'None'],
                  ['Who can open', app.routes[0] ? `${accessOf(app.routes[0])}${app.routes[0].internet ? ', also from the internet' : ', from the home network'}` : 'Nobody'],
                  ['Source', app.source ? `GitHub, ${app.source.repository}` : 'Your compose.yaml'],
                  ['Version', `${app.version}`],
                  ['Secrets', secretsOf(app)],
                ]}
              />
            </Section>
          }
        >
          {app.composition?.error && (
            <Note title="Its compose.yaml cannot be used" action={<ButtonLink word="Edit compose.yaml" to="/apps/$name/compose" params={{ name: app.name }} />}>
              {app.composition.error}
            </Note>
          )}
          {workload && (
            <Section title="Containers">
              <Containers workload={workload} />
            </Section>
          )}
          {app.composition && app.composition.warnings.length > 0 && (
            <Section title="What to know">
              <Lines>
                {app.composition.warnings.map((warning) => (
                  <p key={warning} className="px-4 py-2.5 font-sans">
                    {warning}
                  </p>
                ))}
              </Lines>
            </Section>
          )}
        </Columns>
      )}
    </AppPage>
  )
}

const megabyte = 1024 * 1024

interface Draft {
  memory: string
  settings: Record<string, string>
}

const draftOf = (service: AppService): Draft => ({
  memory: service.memoryLimitBytes > 0n ? String(Math.round(Number(service.memoryLimitBytes) / megabyte)) : '',
  settings: Object.fromEntries(service.settings.map((setting) => [setting.name, setting.value])),
})

function Settings({ app }: { app: App }) {
  const services = app.composition?.services ?? []
  const [drafts, setDrafts] = useState<Record<string, Draft>>({})
  const propose = usePropose()
  const edit = (service: AppService, change: Partial<Draft>) =>
    setDrafts((drafts) => ({ ...drafts, [service.name]: { ...(drafts[service.name] ?? draftOf(service)), ...change } }))
  const changed = services.flatMap((service) => {
    const [before, after] = [draftOf(service), drafts[service.name] ?? draftOf(service)]
    const settings = service.settings.filter((setting) => after.settings[setting.name] !== setting.value).map(({ name }) => ({ name, value: after.settings[name] ?? '' }))
    const memory = after.memory !== before.memory
    if (!memory && settings.length === 0) return []
    return [{ service: service.name, memoryLimitBytes: memory ? BigInt(Math.round(Number(after.memory) || 0) * megabyte) : undefined, settings }]
  })
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'configureApp', value: { name: app.name, version: app.version, services: changed } })
  }
  return (
    <form onSubmit={save} className="flex flex-col gap-6">
      {services.map((service) => {
        const draft = drafts[service.name] ?? draftOf(service)
        return (
          <Section key={service.name} title={service.container} note={service.image}>
            <Fields>
              <TextField
                title="Memory limit in MB"
                numeric
                value={draft.memory}
                onChange={(memory) => edit(service, { memory: memory.replace(/\D/g, '') })}
                hint={draft.memory === '' ? 'No limit' : undefined}
              />
              {service.settings.map(({ name }) => (
                <TextField key={name} title={name} value={draft.settings[name] ?? ''} onChange={(value) => edit(service, { settings: { ...draft.settings, [name]: value } })} />
              ))}
            </Fields>
          </Section>
        )
      })}
      {changed.length > 0 && (
        <div className="border-primary bg-surface sticky bottom-4 flex flex-wrap items-center gap-3 rounded-[10px] border px-4 py-2.5 max-md:bottom-20">
          <span className="flex-1">{count(changed.reduce((sum, service) => sum + service.settings.length + (service.memoryLimitBytes === undefined ? 0 : 1), 0), 'change')}</span>
          <Button word="Discard" onClick={() => setDrafts({})} />
          <Button word="Save" submit disabled={propose.isPending} />
        </div>
      )}
    </form>
  )
}

function RemoveApp({ app }: { app: App }) {
  const [data, setData] = useState(false)
  return (
    <Section title="Remove the app">
      <div className="card flex flex-wrap items-center gap-x-6 gap-y-2 py-1.5 pr-4 max-md:pb-4 max-md:[&>button]:ml-4">
        <div className="flex-1 basis-72">
          <Toggle title="Delete its data and secrets too" text="Otherwise they stay, and an app with the same name uses them again." checked={data} onChange={setData} />
        </div>
        <ChangeButton word="Remove" subject={app.title} change={{ case: 'removeApp', value: { name: app.name, deleteData: data } }} />
      </div>
    </Section>
  )
}

export function AppConfigurationPage() {
  return (
    <AppPage>
      {({ app }) => (
        <>
          <Section title="Settings" note="Values with a secret are in Secrets" actions={<ButtonLink word="Edit compose.yaml" to="/apps/$name/compose" params={{ name: app.name }} />}>
            {/* After a change, the form begins with the new version. */}
            <Settings key={app.version} app={app} />
          </Section>
          <RemoveApp app={app} />
        </>
      )}
    </AppPage>
  )
}

export function AppLogsPage() {
  return <AppPage>{({ app, workload }) => workload && <ContainerLog name={app.name} containers={workload.containers.map((container) => container.name)} />}</AppPage>
}

export function AppVersionsPage() {
  return <AppPage>{({ app }) => <Versions app={app} />}</AppPage>
}

function Versions({ app }: { app: App }) {
  const versions = useCall(['app-versions', app.name], (signal) => api.listAppVersions({ name: app.name }, { signal }), { topics: [Topic.WORKLOADS] })
  return (
    <Load from={versions}>
      {({ versions }) => (
        <Table
          label="Versions"
          rows={versions}
          rowKey={(version) => String(version.version)}
          empty="There are no versions."
          columns={[
            {
              title: 'Version',
              cell: (version) => (
                <span className="flex items-center gap-3 whitespace-nowrap">
                  {version.version}
                  {version.version === app.version && <Status tone="good">runs</Status>}
                </span>
              ),
            },
            { title: 'Images', cell: (version) => version.images.map((image) => <span key={image} className="block break-all">{image}</span>) },
            {
              title: 'What changed',
              wide: true,
              cell: (version) =>
                version.changes.length === 0 ? (
                  <span className="text-muted">Added</span>
                ) : (
                  <details>
                    <summary>{count(version.changes.length, 'line')}</summary>
                    <div className="pt-2">
                      <Difference lines={version.changes} />
                    </div>
                  </details>
                ),
            },
            { title: 'When', wide: true, cell: (version) => version.createTime && <span className="whitespace-nowrap">{when(version.createTime)}</span> },
            { title: 'Who', wide: true, cell: (version) => nameOf(version.actor) },
            {
              title: '',
              cell: (version) =>
                version.version !== app.version && (
                  <Actions>
                    <ChangeButton word="Go back" subject={`to version ${version.version}`} change={{ case: 'restoreAppVersion', value: { name: app.name, version: version.version } }} />
                  </Actions>
                ),
            },
          ]}
        />
      )}
    </Load>
  )
}
