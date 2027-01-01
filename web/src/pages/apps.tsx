import { Link } from '@tanstack/react-router'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Workload } from '../gen/nodekeep/v1/workload_pb'
import { useActivity } from '../runs'
import { Actions, ButtonLink, ChangeButton, ServerLink } from '../ui/action'
import { bytes, sum } from '../ui/format'
import { LiveState, RunLink } from '../ui/live'
import { Line, Load, LongName, Page, Status } from '../ui/parts'
import { Spark } from '../ui/spark'
import { type Column, Table } from '../ui/table'
import { NameLink } from '../ui/table-parts'
import { failedUpdateOf, mainOf, stateOfApp, summaryOf } from './app-row'
import { isBroken, runs } from './container-state'
import { NotManaged } from './not-managed'
import { neededOf } from './offers'
import { newVersionOf, targetsOf } from './patches'
import { Power } from './power'
import { addressOf } from './routes'
import { VersionNote } from './release-notes'
import { PlaceRisk } from './severity'
import { ChangeVersion, CheckVersions, UpdateAll, UpdateButton } from './update'
import { useSamples } from './use-samples'
import { useWorkloads } from './use-workloads'
import { newestVersionOf, tagOf } from './versions'
import { useScanTargets, useTargetsOf } from './vulnerabilities'

const aboutOf = ({ name }: Workload) => ({ kind: SubjectKind.WORKLOAD, name })
const namesOf = ({ containers }: Workload) => containers.map(({ name }) => name)

function State({ app }: { app: Workload }) {
  const { mark, text, more } = stateOfApp(app)
  return (
    <LiveState about={aboutOf(app)}>
      <Status mark={mark}>{text}</Status>
      {more && <span className="second-line @min-[640px]:pl-4">{more}</span>}
    </LiveState>
  )
}

/** Says whether there is a newer version, or why nobody knows that. */
function Newer({ app }: { app: Workload }) {
  const { ended } = useActivity()
  const names = namesOf(app)
  const targets = useTargetsOf(names)
  const main = mainOf(app)?.name
  const back = failedUpdateOf(ended, app.name)
  if (back) {
    return (
      <RunLink id={back.id} aria-label={`${back.text}. Show the update of ${app.title}`}>
        {back.text}
      </RunLink>
    )
  }
  const newer = targets.filter(({ update }) => update)
  const target = newer.find(({ containers }) => main !== undefined && containers.includes(main)) ?? newer[0]
  if (target?.update) {
    const of = targets.length > 1 && main !== undefined && !target.containers.includes(main) ? `${target.containers.find((name) => names.includes(name)) ?? target.title}: ` : ''
    return (
      <Line mark={target.update.doubt ? 'wrong' : 'better'} className="text-bone-1">
        {of}
        {newVersionOf(target.update)}
        {target.update.doubt && (
          <>
            . <VersionNote patch={target.update} />
          </>
        )}
      </Line>
    )
  }
  const [own] = targetsOf(targets, main ? [main] : [])
  const known = own && newestVersionOf(own, app.name)
  if (!known) return null
  // It has the newest one of its major version, and its button leads to the next one.
  if (known.remedy === 'database') return <Line mark="better" className="text-bone-1">{own.versionCheck?.databaseOffers.find((offer) => offer.app === app.name)?.text}</Line>
  return known.mark === 'good' ? 'The newest' : known.mark === 'none' ? known.title : <Line mark={known.mark} className="text-bone-1">{known.title}</Line>
}

function Version({ app }: { app: Workload }) {
  const main = mainOf(app)
  if (!main) return null
  return (
    <>
      <span className="type-mono break-words">{tagOf(main.image)}</span>
      <span className="type-small text-bone-3 mt-0.5 block">
        <Newer app={app} />
      </span>
      {app.sourceChanged && (
        <Link to="/apps/$name/compose" params={{ name: app.name }} search={{ repository: true }} className="link type-small mt-0.5 inline-block">
          compose.yaml has changed in its repository
        </Link>
      )}
    </>
  )
}

/** What the containers of an app use now, and have used in the last day. */
function Use({ app }: { app: Workload }) {
  const names = namesOf(app)
  const { data } = useSamples(names)
  if (!app.containers.some(runs)) return null
  return (
    <span className="flex gap-3.5">
      <span className="flex w-24 flex-none self-end">
        <Spark label={`CPU of ${app.title} in the last 24 hours`} points={(data?.samples ?? []).map(({ time, cpuPercent }) => ({ time, value: cpuPercent }))} top={25} />
      </span>
      <span className="self-baseline whitespace-nowrap">
        {Math.round(sum(app.containers.map(({ cpuPercent }) => cpuPercent)))} %<span className="second-line">{bytes(sum(app.containers.map(({ memoryBytes }) => Number(memoryBytes ?? 0))))}</span>
      </span>
    </span>
  )
}

function AppActions({ app }: { app: Workload }) {
  const names = namesOf(app)
  const targets = useTargetsOf(names)
  const main = mainOf(app)?.name
  const power = { subject: app.title, workload: app.name, containers: app.containers, canStop: app.canStop, broken: isBroken(app) }
  // What gets it to work comes first, and a newer version can wait.
  const needed = neededOf(power)
  const update = <UpdateButton subject={app.title} workload={app.name} containers={names} />
  return (
    <Actions
      about={aboutOf(app)}
      of={app.title}
      more={
        <>
          {needed && update}
          <Power part="menu" {...power} />
          <CheckVersions containers={names} of={app.title} />
          {targets.length > 0 && <ChangeButton word="Scan" subject={app.title} change={{ case: 'scan', value: { targets: targets.map(({ id }) => id) } }} />}
          <ChangeButton word="Back up" subject={app.title} change={{ case: 'backUp', value: { items: [app.name] } }} />
          {app.routes[0] && <ServerLink word="Open" href={addressOf(app.routes[0].host)} label={`Open ${app.title}`} away />}
        </>
      }
    >
      <Power part="row" {...power} />
      {!needed && (targets.some((target) => target.update) ? update : main && <ChangeVersion workload={app.name} container={main} />)}
    </Actions>
  )
}

const columns: Column<Workload>[] = [
  {
    title: 'App',
    width: 269,
    cell: ({ name, title, routes }) => (
      <>
        <NameLink to="/apps/$name" params={{ name }}>
          {title}
        </NameLink>
        {routes[0] && <LongName className="text-bone-3 mt-px block">{routes[0].host}</LongName>}
      </>
    ),
  },
  { title: 'State', stack: 'side', width: 179, cell: (app) => <State app={app} /> },
  { title: 'Version', stack: 'line', rank: 2, width: 213, cell: (app) => <Version app={app} /> },
  { title: 'Load, 24 hours', rank: 3, width: 190, cell: (app) => <Use app={app} /> },
  { title: 'Risk', stack: 'fact', rank: 2, width: 120, cell: ({ name, title }) => <PlaceRisk brief name={title} where={`app/${name}`} /> },
  { title: '', width: 149, cell: (app) => <AppActions app={app} /> },
]

/** What the node hosts. */
export function AppsPage() {
  const workloads = useWorkloads({ usage: true })
  const targets = useScanTargets().data?.targets
  const apps = workloads.data?.apps.toSorted((a, b) => a.title.localeCompare(b.title))
  return (
    <Page
      title="Apps"
      text={apps && targets && summaryOf(apps, targets)}
      actions={
        <>
          {apps && apps.length > 0 && <CheckVersions />}
          <UpdateAll workloads={apps ?? []} />
          {apps?.length !== 0 && <ButtonLink word="Add app" to="/add-app" />}
        </>
      }
    >
      <Load from={workloads}>
        {({ unmanaged }) => (
          <>
            <Table label="Apps" columns={columns} rows={apps} rowKey={({ name }) => name} empty="You host no app yet." emptyAction={<ButtonLink word="Add app" to="/add-app" />} />
            <NotManaged containers={unmanaged} />
          </>
        )}
      </Load>
    </Page>
  )
}
