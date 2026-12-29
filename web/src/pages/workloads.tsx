import { api, Topic, useCall } from '../api'
import { type Container, ContainerHealth, ContainerState, type Workload } from '../gen/nodekeep/v1/workload_pb'
import { Actions, ChangeButton } from '../ui/action'
import { bytes, count } from '../ui/format'
import { type Column, Load, Meter, Page, Status, Table, type Tone } from '../ui/parts'

const useWorkloads = () => useCall(['workloads'], (signal) => api.listWorkloads({}, { signal }), { topics: [Topic.WORKLOADS], every: 15 })

const runs = (container: Container) => container.state === ContainerState.RUNNING || container.state === ContainerState.RESTARTING

function stateOf(container: Container): { tone: Tone; text: string } {
  switch (container.state) {
    case ContainerState.RUNNING:
      if (container.health === ContainerHealth.UNHEALTHY) return { tone: 'critical', text: 'unhealthy' }
      if (container.health === ContainerHealth.STARTING) return { tone: 'running', text: 'starting' }
      return { tone: 'good', text: container.health === ContainerHealth.HEALTHY ? 'healthy' : 'runs' }
    case ContainerState.RESTARTING:
      return { tone: 'critical', text: 'restarting' }
    case ContainerState.PAUSED:
      return { tone: 'medium', text: 'paused' }
    default:
      return { tone: 'muted', text: 'stopped' }
  }
}

const order: Tone[] = ['critical', 'medium', 'running', 'good', 'muted']

/** The state of a workload is the one of its container that needs most attention. */
function stateOfAll(containers: Container[]) {
  const states = containers.map(stateOf).sort((a, b) => order.indexOf(a.tone) - order.indexOf(b.tone))
  const first = states[0] ?? { tone: 'critical' as const, text: 'missing' }
  if (first.tone !== 'muted' && states.some((state) => state.tone === 'muted')) return { tone: 'medium' as const, text: 'partly stopped' }
  return first
}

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

const columns = (kind: string): Column<Row>[] => [
  {
    title: kind,
    cell: ({ workload, container }) =>
      container ? (
        <span className="block md:pl-6">
          {container.name}
          <span className="text-muted block break-all">{container.image}</span>
        </span>
      ) : (
        <span className="block">
          <span className="font-semibold">{workload.title}</span>
          <span className="text-muted block break-all">
            {workload.description || (workload.containers.length === 1 ? workload.containers[0]?.image : count(workload.containers.length, 'container'))}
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
    <Page title="Apps" text="What you host. Each app has one or more containers.">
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
