import { Link } from '@tanstack/react-router'
import type { Container, Workload } from '../gen/nodekeep/v1/workload_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { bytes, count } from '../ui/format'
import { type Column, Load, Meter, Page, Status, Table } from '../ui/parts'
import { runs, stateOf, stateOfAll } from './container-state'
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

const containersOf = (row: Row) => (row.container ? [row.container] : row.workload.containers)
const sum = (values: (number | undefined)[]) => values.reduce<number>((total, value) => total + (value ?? 0), 0)

function Memory({ containers, name }: { containers: Container[]; name: string }) {
  const used = sum(containers.map((container) => Number(container.memoryBytes ?? 0)))
  if (used === 0) return <span className="text-muted">none</span>
  const limit = containers.length === 1 ? containers[0]?.memoryLimitBytes : undefined
  if (!limit) return bytes(used)
  return (
    <span className="flex flex-col gap-1 whitespace-nowrap">
      {bytes(used)} of {bytes(limit)}
      <Meter value={used / Number(limit)} label={`Memory of ${name}`} />
    </span>
  )
}

/** The name of a workload leads to its page. For a service with one container, that is the container. */
function Name({ workload }: { workload: Workload }) {
  const only = workload.containers.length === 1 ? workload.containers[0] : undefined
  const look = 'link font-semibold'
  if (!workload.description) {
    return (
      <Link to="/apps/$name" params={{ name: workload.name }} className={look}>
        {workload.title}
      </Link>
    )
  }
  if (!only) return <span className="font-semibold">{workload.title}</span>
  return (
    <Link to="/containers/$name" params={{ name: only.name }} className={look}>
      {workload.title}
    </Link>
  )
}

const columns = (kind: string): Column<Row>[] => [
  {
    title: kind,
    cell: ({ workload, container }) =>
      container ? (
        <span className="block md:pl-6">
          <Link to="/containers/$name" params={{ name: container.name }} className="link">
            {container.name}
          </Link>
          <span className="text-muted block break-all">{container.image}</span>
        </span>
      ) : (
        <span className="block">
          <Name workload={workload} />
          <span className="text-muted block break-all">
            {workload.description || [workload.hosts[0], count(workload.containers.length, 'container')].filter(Boolean).join(', ')}
          </span>
        </span>
      ),
  },
  {
    title: 'State',
    cell: (row) => {
      const state = row.container ? stateOf(row.container) : stateOfAll(row.workload.containers)
      return <Status tone={state.tone}>{state.text}</Status>
    },
  },
  { title: 'CPU', wide: true, cell: (row) => <span className="whitespace-nowrap">{sum(containersOf(row).map((container) => container.cpuPercent)).toFixed(1)} %</span> },
  { title: 'Memory', wide: true, cell: (row) => <Memory containers={containersOf(row)} name={row.container?.name ?? row.workload.title} /> },
  {
    title: '',
    cell: (row) => {
      const target = { workload: row.workload.name, container: row.container?.name ?? '' }
      const subject = row.container?.name ?? row.workload.title
      const running = containersOf(row).some(runs)
      return (
        <Actions>
          {running && <ChangeButton compact word="Restart" subject={subject} change={{ case: 'restart', value: target }} />}
          {running && row.workload.canStop && <ChangeButton compact word="Stop" subject={subject} change={{ case: 'stop', value: target }} />}
          {!containersOf(row).every(runs) && <ChangeButton compact word="Start" subject={subject} change={{ case: 'start', value: target }} />}
        </Actions>
      )
    },
  },
]

const keyOf = (row: Row) => `${row.workload.name}/${row.container?.name ?? ''}`

export function AppsPage() {
  const workloads = useWorkloads()
  return (
    <Page title="Apps" text="What you host. Each app has one or more containers." actions={<ButtonLink word="Add app" to="/add-app" />}>
      <Load from={workloads}>
        {({ apps }) => <Table label="Apps" columns={columns('App')} rows={rowsOf(apps)} rowKey={keyOf} empty="You host no app yet." />}
      </Load>
    </Page>
  )
}

export function PlatformPage() {
  const workloads = useWorkloads()
  return (
    <Page title="Platform" text="The services your apps need. Nodekeep installs them and keeps them running.">
      <Load from={workloads}>
        {({ platform }) => <Table label="Platform" columns={columns('Service')} rows={rowsOf(platform)} rowKey={keyOf} empty="No service of the platform is installed." />}
      </Load>
    </Page>
  )
}
