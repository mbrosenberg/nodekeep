import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { useSearch } from '@tanstack/react-router'
import { useMemo } from 'react'
import { api, Topic, useCall } from '../api'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { App } from '../gen/nodekeep/v1/app_pb'
import { type Container, ContainerState, type Workload } from '../gen/nodekeep/v1/workload_pb'
import { isAbout, useActivity } from '../runs'
import { Actions, ChangeButton } from '../ui/action'
import { count, sum } from '../ui/format'
import { Section } from '../ui/parts'
import { type Column, Table } from '../ui/table'
import { AppPage } from './app-page'
import { mainFirst, mainOf } from './app-row'
import { ContainerName, CvesCell, StateCell, VersionCell } from './container-cells'
import { runs, stateOf } from './container-state'
import { eventsOfApp, startingNow } from './load-events'
import { Power } from './power'
import { ChangeVersion, UpdateButton } from './update'
import { Usage } from './usage'
import type { Span } from './usage-span'

const day = 86_400_000

export function AppOverviewPage() {
  return (
    <AppPage tab="Overview">
      {({ app, workload }) =>
        workload && (
          <>
            <Section title="Containers" note={workload.containers.length > 0 && <span className="max-md:hidden">{`${workload.containers.length}, from ${app.source ? `${app.source.file || 'compose.yaml'} of ${app.source.repository}` : 'your compose.yaml'}`}</span>}>
              <Containers app={app} workload={workload} />
            </Section>
            {workload.containers.length > 0 && <AppLoad workload={workload} />}
          </>
        )
      }
    </AppPage>
  )
}

interface ContainerOfApp {
  container: Container
  workload: Workload
  /** Its name in the compose.yaml. */
  service?: string
  /** The button of the page is about this one. */
  isMain: boolean
  /** Its data stays with this version, which gets no fixes any more. The page says what to do. */
  isOld: boolean
  /** The next version of a database, such as "PostgreSQL 19". Its data has to move for it. */
  newer?: string
}

const aboutOf = ({ container, workload }: ContainerOfApp) => ({ kind: SubjectKind.CONTAINER, name: container.name, workload: workload.name })

function ContainerActions(row: ContainerOfApp) {
  const { container, workload, service, isMain, isOld } = row
  const power = { single: true, subject: container.name, workload: workload.name, containers: [container], canStop: workload.canStop }
  return (
    <Actions
      about={aboutOf(row)}
      of={container.name}
      more={
        <>
          <Power part="menu" {...power} />
          <ChangeButton word="Scan" subject={container.name} change={{ case: 'scan', value: { targets: [container.image] } }} />
        </>
      }
    >
      <Power part="row" {...power} />
      {!isMain && service && <UpdateButton subject={container.name} workload={workload.name} containers={[container.name]} service={service} />}
      {!isOld && <ChangeVersion workload={workload.name} container={container.name} />}
    </Actions>
  )
}

const columns: Column<ContainerOfApp>[] = [
  {
    title: 'Container',
    width: 358,
    cell: ({ container }) => <ContainerName container={container} />,
  },
  { title: 'State', stack: 'side', width: 247, cell: (row) => <StateCell about={aboutOf(row)} state={stateOf(row.container)} containers={[row.container]} /> },
  { title: 'Version', stack: 'fact', width: 224, cell: (row) => <VersionCell container={row.container} workload={row.workload.name} about={aboutOf(row)} newer={row.newer} /> },
  { title: 'CVEs', stack: 'fact', rank: 2, width: 141, cell: ({ container }) => <CvesCell container={container} /> },
  { title: '', width: 150, cell: (row) => <ContainerActions {...row} /> },
]

function Containers({ app, workload }: { app: App; workload: Workload }) {
  const main = mainOf(workload)?.name
  // The note about their last fix has the button already.
  const old = app.databases.filter(({ lastFixTime }) => lastFixTime).map(({ container }) => container)
  const rows = mainFirst(workload.containers, workload, ({ name }) => name).map((container) => ({
    container,
    workload,
    service: app.composition?.services.find((service) => service.container === container.name)?.name,
    isMain: container.name === main,
    isOld: old.includes(container.name),
    newer: app.databases.find((database) => database.container === container.name)?.newer,
  }))
  return (
    <Table
      label="Containers"
      columns={columns}
      rows={rows}
      rowKey={({ container }) => container.name}
      empty={workload.interruption ? 'Its containers are gone.' : 'Its containers are gone. Start it again with a change in its settings.'}
    />
  )
}

/** What the containers of an app use together, and what has happened to them meanwhile. */
function AppLoad({ workload: { name, containers } }: { workload: Workload }) {
  const span: Span = useSearch({ strict: false })
  const days = span.days ?? 1
  const subject = useMemo(() => ({ kind: SubjectKind.WORKLOAD, name }), [name])
  const history = useCall(['history', 'app', name, days], (signal) => api.listHistory({ subject, sinceTime: timestampFromMs(Date.now() - days * day), pageSize: 200 }, { signal }), { topics: [Topic.RUNS] })
  const { running } = useActivity()
  const { all, starts } = useMemo(() => eventsOfApp(history.data?.entries ?? [], running.filter((run) => isAbout(run, subject)), days), [history.data, running, subject, days])
  // A backup pauses them for a moment, and they keep their memory.
  const limits = containers.filter((container) => runs(container) || container.state === ContainerState.PAUSED).map(({ memoryLimitBytes }) => Number(memoryLimitBytes))
  const limit = limits.length > 0 && limits.every((limit) => limit > 0) ? BigInt(sum(limits)) : undefined
  const many = containers.length === 2 ? 'Both containers together' : containers.length > 2 ? `All ${count(containers.length, 'container')} together` : undefined
  const now = history.dataUpdatedAt
  const anew = startingNow(containers, now)
  return <Usage containers={containers.map(({ name }) => name)} limit={limit} note={many} events={all} starts={anew.length > 0 ? [...anew, ...starts.filter(({ isLive }) => !isLive)] : starts} />
}
