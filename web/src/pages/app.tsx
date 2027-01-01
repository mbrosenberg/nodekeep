import { Link, useParams } from '@tanstack/react-router'
import { type FormEvent, type ReactNode, useState } from 'react'
import { api, Topic, useCall } from '../api'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { App, AppService } from '../gen/nodekeep/v1/app_pb'
import type { Container, Interruption, Workload } from '../gen/nodekeep/v1/workload_pb'
import { Actions, Button, ButtonLink, ChangeButton, ServerLink } from '../ui/action'
import { useDraft } from '../ui/draft'
import { LiveLog } from '../ui/live-log'
import { Fields, TextField, Toggle } from '../ui/form'
import { count, nameOf, when } from '../ui/format'
import { Difference, Facts, Rows, Load, LongName, Note, Page, Section, Status, Tabs } from '../ui/parts'
import { Table } from '../ui/table'
import { usePropose } from '../ui/propose'
import { ContainerName, ContainerStatus } from './container-name'
import { stateOfAll } from './container-state'
import { DatabaseNotes } from './database'
import { LastBackup } from './last-backup'
import { Memory } from './memory'
import { OutgoingConnections } from './outgoing'
import { Power } from './power'
import { accessOf, addressOf } from './routes'
import { SecretAccess } from './secret-access'
import { PlaceRisk } from './severity'
import { SingleSignOn } from './sign-on'
import { ChangeVersion, CheckVersions, NewestVersion, UpdateButton } from './update'
import { Usage } from './usage'
import { useApp } from './use-app'
import { useGroups } from './use-people'
import { useWorkloads } from './use-workloads'
import { Warnings } from './warnings'

interface Shown {
  app: App
  workload?: Workload
}

function AppPage({ children }: { children: (shown: Shown) => ReactNode }) {
  const { name } = useParams({ strict: false }) as { name: string }
  const app = useApp(name)
  const workload = useWorkloads({ usage: true }).data?.apps.find((app) => app.name === name)
  return (
    <Load from={app}>
      {(app) => {
        const state = workload && stateOfAll(workload)
        const containers = workload?.containers.map(({ name }) => name)
        const route = app.routes[0]
        const power = workload && { subject: app.title, workload: name, containers: workload.containers, canStop: workload.canStop, gone: workload.interruption?.incomplete }
        return (
          <Page
            title={app.title}
            path={[{ title: 'Apps', link: { to: '/apps' } }]}
            about={{ kind: SubjectKind.WORKLOAD, name: name }}
            status={state && <Status mark={state.mark}>{state.text}</Status>}
            text={route?.host}
            actions={
              <>
                {containers && <UpdateButton subject={app.title} workload={name} containers={containers} />}
                {power && <Power part="first" {...power} />}
                {route && <ServerLink word="Open" href={addressOf(route.host)} label={`Open ${app.title}`} away />}
              </>
            }
            more={
              <>
                {containers && <CheckVersions containers={containers} />}
                {power && <Power part="others" {...power} />}
              </>
            }
          >
            <Tabs
              label={app.title}
              tabs={[
                { title: 'Overview', link: { to: '/apps/$name', params: { name } } },
                { title: 'Configuration', link: { to: '/apps/$name/configuration', params: { name } } },
                { title: 'Connections', link: { to: '/apps/$name/connections', params: { name } } },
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

/** An app that waits for its repair after an interruption. */
function Interrupted({ title, name, interruption }: { title: string; name: string; interruption: Interruption }) {
  return (
    <Note
      title={interruption.incomplete ? `${title} stays stopped, because its data may be incomplete` : `${title} is not repaired yet`}
      action={<ChangeButton word="Try again" subject={`to repair ${title}`} change={{ case: 'repairWorkload', value: { workload: name } }} />}
    >
      “{interruption.runTitle}” did not finish. {interruption.problem}
      {interruption.nextTime && ` Nodekeep tries again ${when(interruption.nextTime)}.`}
      {interruption.incomplete && ' If you start it before, it goes on with what is there, and Nodekeep does not repair it any more.'}
    </Note>
  )
}

function Containers({ app, workload }: Shown & { workload: Workload }) {
  // The note about their last fix has the button already.
  const ended = app.databases.filter(({ lastFixTime }) => lastFixTime).map(({ container }) => container)
  return (
    <Table<Container>
      label="Containers"
      rows={workload.containers}
      rowKey={(container) => container.name}
      empty={workload.interruption ? 'Its containers are gone.' : 'Its containers are gone. Start it again with a change in its configuration.'}
      columns={[
        { title: 'Container', cell: (container) => <ContainerName container={container} /> },
        { title: 'State', stack: 'side', cell: (container) => <ContainerStatus container={container} workload={workload.name} /> },
        { title: 'Vulnerabilities', cell: (container) => <PlaceRisk brief name={container.name} where={`container/${container.name}`} /> },
        { title: 'Newest version', stack: 'line', cell: (container) => <NewestVersion workload={app.name} container={container.name} /> },
        {
          title: 'Memory',
          rank: 2,
          cell: (container) => <Memory containers={[container]} name={container.name} />,
        },
        {
          title: '',
          cell: (container) => (
            <Actions
              about={{ kind: SubjectKind.CONTAINER, name: container.name, workload: workload.name }}
              of={container.name}
              more={<Power part="menu" single subject={container.name} workload={workload.name} containers={[container]} canStop={workload.canStop} />}
            >
              {!ended.includes(container.name) && <ChangeVersion workload={app.name} container={container.name} />}
              <Power part="row" single subject={container.name} workload={workload.name} containers={[container]} canStop={workload.canStop} />
            </Actions>
          ),
        },
      ]}
    />
  )
}

/** Several containers have a limit each, and none together. */
function AppUsage({ containers }: { containers: Container[] }) {
  return <Usage containers={containers.map(({ name }) => name)} limit={containers.length === 1 ? containers[0]?.memoryLimitBytes : undefined} />
}

function Addresses({ app }: { app: App }) {
  if (app.routes.length === 0) {
    return (
      <Link to="/network/address" search={{ app: app.name }} className="link">
        Add address
      </Link>
    )
  }
  return app.routes.map(({ host }) => (
    <Link key={host} to="/network/address" search={{ host }} className="link block">
      {host}
    </Link>
  ))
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
  const groups = useGroups()
  return (
    <AppPage>
      {({ app, workload }) => (
        <>
          {app.composition?.error && (
            <Note title="Its compose.yaml cannot be used" action={<ButtonLink word="Edit compose.yaml" to="/apps/$name/compose" params={{ name: app.name }} />}>
              {app.composition.error}
            </Note>
          )}
          {workload?.interruption ? (
            <Interrupted title={app.title} name={app.name} interruption={workload.interruption} />
          ) : workload?.problem ? (
            <Note title={`${app.title} does not work`} action={workload.waitsForDisk ? <ButtonLink word="Show" label="Show the disks" to="/storage" /> : <ButtonLink word="Open logs" to="/apps/$name/logs" params={{ name: app.name }} />}>
              {workload.problem}
            </Note>
          ) : null}
          {app.source && app.sourceChange && (
            <Note mark="better" title={`compose.yaml has changed in ${app.source.repository}`} action={<ButtonLink word="Show" to="/apps/$name/compose" params={{ name: app.name }} search={{ repository: true }} />}>
              {app.sourceChange.ref} has {count(app.sourceChange.changes.length, 'line')} that differ. {app.title} goes on with its own file until you save another one.
            </Note>
          )}
          <DatabaseNotes app={app} />
          {workload && (
            <Section title="Containers">
              <Containers app={app} workload={workload} />
            </Section>
          )}
          <LastBackup name={app.name} title={app.title} />
          {workload && workload.containers.length > 0 && <AppUsage containers={workload.containers} />}
          {app.composition && app.composition.warnings.length > 0 && (
            <Section title="What to know">
              <Rows>
                <Warnings warnings={app.composition.warnings} />
              </Rows>
            </Section>
          )}
          <Section title="About">
            <Facts
              facts={[
                ['Address', <Addresses key="address" app={app} />],
                ['Who can open', app.routes[0] ? `${accessOf(app.routes[0], groups.data?.groups)}${app.routes[0].internet ? ', also from the internet' : ', from the home network'}` : 'Nobody'],
                ['Source', app.source ? `GitHub, ${app.source.repository}` : 'Your compose.yaml'],
                ['Version', `${app.version}`],
                ['Secrets', secretsOf(app)],
              ]}
            />
          </Section>
        </>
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
  // Each draft has all settings of its service, so it must not reach another version.
  const { draft: drafts, change, savedBy } = useDraft<Record<string, Draft | undefined>>(`settings of version ${app.version}`, {})
  const propose = usePropose(undefined, savedBy)
  const edit = (service: AppService, part: Partial<Draft>) => change({ [service.name]: { ...(drafts[service.name] ?? draftOf(service)), ...part } })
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
    <form onSubmit={save} className="flex flex-col gap-10">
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
        <div className="raised sticky bottom-4 flex flex-wrap items-center gap-2 py-2 pr-2 pl-4 max-md:bottom-20">
          <span className="flex-1">{count(changed.reduce((sum, service) => sum + service.settings.length + (service.memoryLimitBytes === undefined ? 0 : 1), 0), 'change')}</span>
          <Button word="Save" submit disabled={propose.isPending} />
          <Button word="Discard" onClick={() => change(Object.fromEntries(services.map(({ name }) => [name, undefined])))} />
        </div>
      )}
    </form>
  )
}

function RemoveApp({ app }: { app: App }) {
  const [data, setData] = useState(false)
  return (
    <Section title="Remove the app">
      <div data-rows className="flex flex-wrap items-center gap-x-6 gap-y-2 py-1.5">
        <div className="flex-1 basis-72">
          <Toggle title="Remove its data and secrets too" text="Nodekeep keeps them for 7 days, then they are gone. Otherwise they stay, and an app with the same name uses them again." checked={data} onChange={setData} />
        </div>
        <ChangeButton word="Remove" subject={app.title} change={{ case: 'removeApp', value: { name: app.name, deleteData: data } }} then={{ to: { to: '/apps' } }} />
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
            <Settings key={`${app.name} ${app.version}`} app={app} />
          </Section>
          <SingleSignOn key={`${app.name} ${app.signOn?.callbacks.join()}`} app={app} />
          <SecretAccess app={app.name} />
          <RemoveApp app={app} />
        </>
      )}
    </AppPage>
  )
}

export function AppConnectionsPage() {
  return <AppPage>{({ app }) => <OutgoingConnections app={app} />}</AppPage>
}

export function AppLogsPage() {
  return <AppPage>{({ app, workload }) => workload && <LiveLog name={app.name} from={{ containers: workload.containers.map((container) => container.name) }} />}</AppPage>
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
                  {version.version === app.version && <Status mark="good">runs</Status>}
                </span>
              ),
            },
            { title: 'Images', cell: (version) => version.images.map((image) => <LongName key={image} className="block">{image}</LongName>) },
            {
              title: 'What changed',
              rank: 3,
              cell: (version) =>
                version.changes.length === 0 ? (
                  <span className="text-bone-3">Added</span>
                ) : (
                  <details>
                    <summary>{count(version.changes.length, 'line')}</summary>
                    <div className="pt-2">
                      <Difference lines={version.changes} />
                    </div>
                  </details>
                ),
            },
            { title: 'When', rank: 3, cell: (version) => version.createTime && <span className="whitespace-nowrap">{when(version.createTime)}</span> },
            { title: 'Who', rank: 3, cell: (version) => nameOf(version.actor) },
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
