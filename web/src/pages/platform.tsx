import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Container, Workload } from '../gen/nodekeep/v1/workload_pb'
import type { About } from '../runs'
import { Actions } from '../ui/action'
import { sum } from '../ui/format'
import { LiveState } from '../ui/live'
import { Load, Section, Status } from '../ui/parts'
import { type Column, Table } from '../ui/table'
import { NameLink } from '../ui/table-parts'
import { ContainerName } from './container-name'
import { isBroken, stateOf, stateOfAll } from './container-state'
import { Memory } from './memory'
import { NodeFrame } from './node'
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

/** The name of a service with one container leads to that container. */
function Name({ workload: { title, containers } }: { workload: Workload }) {
  const [only, ...others] = containers
  if (!only || others.length > 0) return <span className="type-name">{title}</span>
  return (
    <NameLink to="/containers/$name" params={{ name: only.name }}>
      {title}
    </NameLink>
  )
}

const columns: Column<Row>[] = [
  {
    title: 'Service',
    cell: ({ workload, container }) =>
      container ? (
        <span className="block @min-[640px]:pl-6">
          <ContainerName container={container} />
        </span>
      ) : (
        <span className="block">
          <Name workload={workload} />
          <span className="second-line">{workload.description}</span>
        </span>
      ),
  },
  {
    title: 'State',
    stack: 'side',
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
    stack: 'line',
    cell: (row) => {
      const only = onlyOf(row)
      return only && <NewestVersion workload={row.workload.name} container={only} />
    },
  },
  { title: 'CPU', rank: 2, cell: (row) => <span className="whitespace-nowrap">{sum(containersOf(row).map((container) => container.cpuPercent)).toFixed(1)} %</span> },
  { title: 'Memory', rank: 2, cell: (row) => <Memory containers={containersOf(row)} name={row.container?.name ?? row.workload.title} /> },
  {
    title: '',
    cell: (row) => {
      const { workload, container } = row
      const only = onlyOf(row)
      const subject = container?.name ?? workload.title
      const power = { single: container !== undefined, subject, workload: workload.name, containers: containersOf(row), canStop: workload.canStop, broken: !container && isBroken(workload) }
      return (
        <Actions about={aboutOf(row)} of={subject} more={<Power part="menu" {...power} />}>
          {only && <ChangeVersion workload={workload.name} container={only} />}
          {!container && <UpdateButton subject={workload.title} workload={workload.name} containers={workload.containers.map(({ name }) => name)} />}
          <Power part="row" {...power} />
        </Actions>
      )
    },
  },
]

const keyOf = (row: Row) => `${row.workload.name}/${row.container?.name ?? ''}`

export function PlatformPage() {
  const workloads = useWorkloads({ usage: true })
  return (
    <NodeFrame tab="Platform">
      <NodekeepVersion />
      <Section title="Services" note="What your apps need. Nodekeep installs them and keeps them running" actions={<><UpdateAll workloads={workloads.data?.platform ?? []} /><CheckVersions /></>}>
        <Load from={workloads}>
          {({ platform }) => <Table label="Platform" columns={columns} rows={rowsOf(platform)} rowKey={keyOf} empty="No service of the platform is installed." />}
        </Load>
      </Section>
    </NodeFrame>
  )
}
