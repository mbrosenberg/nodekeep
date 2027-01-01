import { Link } from '@tanstack/react-router'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Container, Workload } from '../gen/nodekeep/v1/workload_pb'
import type { About } from '../runs'
import { Actions, ButtonLink } from '../ui/action'
import { count, sum } from '../ui/format'
import { LiveState } from '../ui/live'
import { type Column, Load, LongName, Page, Section, Status, Table } from '../ui/parts'
import { ContainerName } from './container-name'
import { stateOf, stateOfAll } from './container-state'
import { Memory } from './memory'
import { NodeFrame } from './node'
import { NotManaged } from './not-managed'
import { Power } from './power'
import { NodekeepVersion } from './release'
import { PlaceRisk } from './severity'
import { ChangeVersion, CheckVersions, NewestVersion, UpdateAll, UpdateButton } from './update'
import { useWorkloads } from './use-workloads'

interface Row {
  workload: Workload
  /** Absent for the row of the workload itself. */
  container?: Container
}

/** A workload with one container is one row. */
const rowsOf = (workloads: Workload[]): Row[] =>
  workloads.flatMap((workload) => [
    { workload },
    ...(workload.containers.length > 1 ? workload.containers.map((container) => ({ workload, container })) : []),
  ])

/** The container whose version a row shows. A workload with several has none of its own. */
const onlyOf = ({ workload, container }: Row) => (container ?? (workload.containers.length === 1 ? workload.containers[0] : undefined))?.name

const aboutOf = ({ workload, container }: Row): About => (container ? { kind: SubjectKind.CONTAINER, name: container.name, workload: workload.name } : { kind: SubjectKind.WORKLOAD, name: workload.name })

const containersOf = (row: Row) => (row.container ? [row.container] : row.workload.containers)

/** The name of a workload leads to its page. For a service with one container, that is the container. */
function Name({ workload }: { workload: Workload }) {
  const only = workload.containers.length === 1 ? workload.containers[0] : undefined
  const look = 'link type-name'
  if (!workload.description) {
    return (
      <Link to="/apps/$name" params={{ name: workload.name }} className={look}>
        {workload.title}
      </Link>
    )
  }
  if (!only) return <span className="type-name">{workload.title}</span>
  return (
    <Link to="/containers/$name" params={{ name: only.name }} className={look}>
      {workload.title}
    </Link>
  )
}

/** What a service does, the image of an app, or how many containers it has. */
function About({ workload: { description, containers, routes } }: { workload: Workload }) {
  if (description) return description
  if (containers.length === 1) return <LongName>{containers[0]?.image ?? ''}</LongName>
  return (
    <>
      {routes[0] && <><LongName>{routes[0].host}</LongName>, </>}
      <span className="whitespace-nowrap">{count(containers.length, 'container')}</span>
    </>
  )
}

const columns = (kind: string): Column<Row>[] => [
  {
    title: kind,
    cell: ({ workload, container }) =>
      container ? (
        <span className="block md:pl-6">
          <ContainerName container={container} />
        </span>
      ) : (
        <span className="block">
          <Name workload={workload} />
          <span className="text-bone-3 block">
            <About workload={workload} />
          </span>
          {workload.sourceChanged && (
            <Link to="/apps/$name/compose" params={{ name: workload.name }} search={{ repository: true }} className="link">
              compose.yaml has changed in its repository
            </Link>
          )}
        </span>
      ),
  },
  {
    title: 'State',
    cell: (row) => {
      const state = row.container ? stateOf(row.container) : stateOfAll(row.workload)
      return (
        <LiveState about={aboutOf(row)}>
          <Status mark={state.mark}>{state.text}</Status>
        </LiveState>
      )
    },
  },
  {
    title: 'Vulnerabilities',
    cell: (row) => <PlaceRisk brief name={row.container?.name ?? row.workload.title} where={row.container ? `container/${row.container.name}` : `app/${row.workload.name}`} />,
  },
  {
    title: 'Newest version',
    below: true,
    cell: (row) => {
      const only = onlyOf(row)
      return only && <NewestVersion workload={row.workload.name} container={only} />
    },
  },
  { title: 'CPU', wide: 'very', cell: (row) => <span className="whitespace-nowrap">{sum(containersOf(row).map((container) => container.cpuPercent)).toFixed(1)} %</span> },
  { title: 'Memory', wide: 'very', cell: (row) => <Memory containers={containersOf(row)} name={row.container?.name ?? row.workload.title} /> },
  {
    title: '',
    cell: (row) => {
      const { workload, container } = row
      const only = onlyOf(row)
      return (
        <Actions about={aboutOf(row)}>
          {only && <ChangeVersion workload={workload.name} container={only} />}
          {!container && <UpdateButton subject={workload.title} workload={workload.name} containers={workload.containers.map(({ name }) => name)} />}
          <Power
            compact
            single={container !== undefined}
            subject={container?.name ?? workload.title}
            workload={workload.name}
            containers={containersOf(row)}
            canStop={workload.canStop}
          />
        </Actions>
      )
    },
  },
]

const keyOf = (row: Row) => `${row.workload.name}/${row.container?.name ?? ''}`

export function AppsPage() {
  const workloads = useWorkloads({ usage: true })
  return (
    <Page title="Apps" text="What you host. Each app has one or more containers." actions={<><UpdateAll workloads={workloads.data?.apps ?? []} /><CheckVersions /><ButtonLink word="Add app" to="/add-app" /></>}>
      <Load from={workloads}>
        {({ apps, unmanaged }) => (
          <>
            <Table label="Apps" columns={columns('App')} rows={rowsOf(apps)} rowKey={keyOf} empty="You host no app yet." />
            <NotManaged containers={unmanaged} />
          </>
        )}
      </Load>
    </Page>
  )
}

export function PlatformPage() {
  const workloads = useWorkloads({ usage: true })
  return (
    <NodeFrame tab="Platform">
      <NodekeepVersion />
      <Section title="Services" note="What your apps need. Nodekeep installs them and keeps them running" actions={<><UpdateAll workloads={workloads.data?.platform ?? []} /><CheckVersions /></>}>
        <Load from={workloads}>
          {({ platform }) => <Table label="Platform" columns={columns('Service')} rows={rowsOf(platform)} rowKey={keyOf} empty="No service of the platform is installed." />}
        </Load>
      </Section>
    </NodeFrame>
  )
}
