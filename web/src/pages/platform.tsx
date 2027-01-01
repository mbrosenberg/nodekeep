import { useMutation } from '@tanstack/react-query'
import { api, messageOf } from '../api'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Container, Workload } from '../gen/nodekeep/v1/workload_pb'
import type { About } from '../runs'
import { Actions, Button, ButtonLink, ChangeButton } from '../ui/action'
import { when } from '../ui/format'
import { Icon } from '../ui/icons'
import { useNotice } from '../ui/notice-context'
import { Line, Load, Section } from '../ui/parts'
import { type Column, Table } from '../ui/table'
import { NameLink } from '../ui/table-parts'
import { ContainerName, CvesCell, StateCell, VersionCell } from './container-cells'
import { isBroken, stateOf, stateOfAll } from './container-state'
import { NodeFrame } from './node-frame'
import { neededOf } from './offers'
import { Power } from './power'
import { ChangeVersion, CheckVersions, UpdateAll, UpdateButton } from './update'
import { useRelease } from './use-session'
import { useWorkloads } from './use-workloads'
import { useTargetsOf } from './vulnerabilities'

interface Row {
  workload: Workload
  /** Absent for the row of the workload itself. */
  container?: Container
}

/** Nodekeep itself is a part of the platform. Its versions come from its own releases, and not from a registry. */
const own = 'nodekeep'
const isOwn = ({ workload }: Row) => workload.name === own

/** A workload with one container is one row. Nodekeep comes first. */
const rowsOf = (workloads: Workload[]): Row[] =>
  workloads
    .toSorted((a, b) => Number(b.name === own) - Number(a.name === own))
    .flatMap((workload) => [{ workload }, ...(workload.containers.length > 1 ? workload.containers.map((container) => ({ workload, container })) : [])])

/** The container whose version a row shows. A workload with several has none of its own. */
const onlyOf = ({ workload, container }: Row) => container ?? (workload.containers.length === 1 ? workload.containers[0] : undefined)

const aboutOf = ({ workload, container }: Row): About => (container ? { kind: SubjectKind.CONTAINER, name: container.name, workload: workload.name } : { kind: SubjectKind.WORKLOAD, name: workload.name })

const containersOf = ({ workload, container }: Row) => (container ? [container] : workload.containers)

/** The name of a service with one container leads to that container. */
function Name(row: Row) {
  const { workload, container } = row
  const only = onlyOf(row)
  if (container) {
    return (
      <span className="block @min-[640px]:pl-6">
        <ContainerName container={container} />
      </span>
    )
  }
  return (
    <span className="relative block @min-[640px]:pl-6">
      <Icon name="layers" className="text-bone-3 absolute top-0.5 left-0 @max-[640px]:hidden" />
      {only ? (
        <NameLink to="/containers/$name" params={{ name: only.name }}>
          {workload.title}
        </NameLink>
      ) : (
        <span className="type-name">{workload.title}</span>
      )}
      <span className="second-line">{workload.description}</span>
    </span>
  )
}

function OwnVersion() {
  const { data: release } = useRelease()
  if (!release) return null
  const { version, newer, notesUrl, checkTime } = release
  return (
    <>
      <span className="type-mono">{version}</span>
      <span className="type-small text-bone-3 mt-0.5 block">
        {newer ? (
          <Line mark="better" className="text-bone-1 gap-1.5!">
            {newer} is there.{' '}
            <a href={notesUrl} target="_blank" rel="noreferrer" className="link">
              Release notes
            </a>
          </Line>
        ) : checkTime ? (
          <span title={`Checked ${when(checkTime)}`}>The newest</span>
        ) : (
          'Not checked yet'
        )}
      </span>
    </>
  )
}

/** Looks whether there is a newer version of Nodekeep. */
function CheckRelease() {
  const notice = useNotice()
  const check = useMutation({ mutationFn: () => api.findRelease({}), onError: (error) => notice(messageOf(error)) })
  return <Button word="Check" label="Check Nodekeep for new versions" disabled={check.isPending} onClick={() => check.mutate()} />
}

function RowActions(row: Row) {
  const { workload, container } = row
  const only = onlyOf(row)
  const [target] = useTargetsOf(only ? [only.name] : [])
  const newer = useRelease().data?.newer
  const subject = container?.name ?? workload.title
  const power = { single: container !== undefined, subject, workload: workload.name, containers: containersOf(row), canStop: workload.canStop, broken: !container && isBroken(workload) }
  const update = container ? null : isOwn(row) ? (
    newer && <ChangeButton word="Update" subject="Nodekeep" change={{ case: 'updateNodekeep', value: { version: newer } }} />
  ) : (
    <UpdateButton subject={workload.title} workload={workload.name} containers={workload.containers.map(({ name }) => name)} />
  )
  // What gets it to work comes first, and a newer version can wait.
  const isNeeded = neededOf(power) !== undefined
  return (
    <Actions
      about={aboutOf(row)}
      of={subject}
      more={
        <>
          {isNeeded && update}
          <Power part="menu" {...power} />
          {target && <ChangeButton word="Scan" subject={subject} change={{ case: 'scan', value: { targets: [target.id] } }} />}
          {isOwn(row) ? <CheckRelease /> : only && <CheckVersions containers={[only.name]} of={subject} />}
          {only && <ButtonLink word="Show log" label={`Show the log of ${subject}`} to="/containers/$name/logs" params={{ name: only.name }} />}
        </>
      }
    >
      <Power part="row" {...power} />
      {!isNeeded && update}
      {only && <ChangeVersion workload={workload.name} container={only.name} />}
    </Actions>
  )
}

const columns: Column<Row>[] = [
  { title: 'Service', width: 336, cell: (row) => <Name {...row} /> },
  { title: 'State', stack: 'side', width: 201, cell: (row) => <StateCell about={aboutOf(row)} state={row.container ? stateOf(row.container) : stateOfAll(row.workload)} containers={containersOf(row)} problem={row.container ? undefined : row.workload.problem} /> },
  {
    title: 'Version',
    stack: 'fact',
    width: 269,
    cell: (row) => {
      if (isOwn(row)) return <OwnVersion />
      const only = onlyOf(row)
      return only && <VersionCell container={only} workload={row.workload.name} about={aboutOf(row)} />
    },
  },
  {
    title: 'CVEs',
    stack: 'fact',
    rank: 2,
    width: 164,
    cell: (row) => {
      const only = onlyOf(row)
      return only && <CvesCell container={only} />
    },
  },
  { title: '', width: 150, cell: (row) => <RowActions {...row} /> },
]

const keyOf = (row: Row) => `${row.workload.name}/${row.container?.name ?? ''}`

export function PlatformPage() {
  const workloads = useWorkloads()
  return (
    <NodeFrame tab="Platform">
      <Section
        title="Platform"
        note={<span className="max-md:hidden">What your apps need. Nodekeep installs these and keeps them running.</span>}
        actions={
          <>
            <ChangeButton word="Check" kind="plain" subject="for new versions" change={{ case: 'scan', value: { versionsOnly: true } }} />
            <UpdateAll workloads={workloads.data?.platform ?? []} />
          </>
        }
      >
        <Load from={workloads}>{({ platform }) => <Table label="Platform" columns={columns} rows={rowsOf(platform)} rowKey={keyOf} empty="No service of the platform is installed." />}</Load>
        <p className="type-small text-bone-3">They run in containers, like your apps. They are here and not under Apps, because Nodekeep owns them.</p>
      </Section>
    </NodeFrame>
  )
}
