import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { Link, useParams } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { api, Topic, useCall } from '../api'
import { EnvironmentOrigin, type GetContainerResponse, ProblemSolution, type Sample } from '../gen/nodekeep/v1/container_pb'
import { ButtonLink, ChangeButton } from '../ui/action'
import { Chart } from '../ui/chart'
import { ContainerLog } from '../ui/container-log'
import { bytes, count, when } from '../ui/format'
import { Icon } from '../ui/icons'
import { Facts, Lines, Load, Note, Page, Section, Status, Table, Tabs } from '../ui/parts'
import { runs, stateOf } from './container-state'
import { Power } from './power'
import { ContainerCounts } from './severity'

type Shown = GetContainerResponse & { container: NonNullable<GetContainerResponse['container']> }

function ContainerPage({ children }: { children: (shown: Shown) => ReactNode }) {
  const { name } = useParams({ strict: false }) as { name: string }
  const details = useCall(
    ['container', name],
    async (signal) => {
      const response = await api.getContainer({ name }, { signal })
      if (!response.container) throw new Error('There is no such container')
      return response as Shown
    },
    { topics: [Topic.WORKLOADS], every: 15 },
  )
  return (
    <Load from={details}>
      {(shown) => {
        const { container, workload, workloadTitle, platform, canStop } = shown
        const state = stateOf(container)
        const app = workload && !platform
        return (
          <Page
            title={name}
            path={
              app
                ? [{ title: 'Apps', link: { to: '/apps' } }, { title: workloadTitle, link: { to: '/apps/$name', params: { name: workload } } }]
                : [platform ? { title: 'Platform', link: { to: '/platform' } } : { title: 'Docker', link: { to: '/docker/unmanaged' } }]
            }
            status={<Status tone={state.tone}>{state.text}</Status>}
            text={container.image}
            actions={
              <>
                {!workload && <ButtonLink word="Take over" to="/add-app" search={{ container: name }} />}
                <ChangeButton word="Scan" subject={name} change={{ case: 'scan', value: { targets: [container.image] } }} />
                <Power single subject={name} workload={workload} containers={[container]} canStop={canStop} />
              </>
            }
          >
            <Tabs
              label={name}
              tabs={[
                { title: 'Overview', link: { to: '/containers/$name', params: { name } } },
                { title: 'Logs', link: { to: '/containers/$name/logs', params: { name } } },
                { title: 'Terminal', link: { to: '/containers/$name/terminal', params: { name } } },
              ]}
            />
            {children(shown)}
          </Page>
        )
      }}
    </Load>
  )
}

const restarts: Record<string, string> = {
  'unless-stopped': 'Always, unless you stop it',
  always: 'Always',
  'on-failure': 'After an error',
  no: 'Never',
}

const origins: Record<EnvironmentOrigin, string> = {
  [EnvironmentOrigin.UNSPECIFIED]: '',
  [EnvironmentOrigin.COMPOSE]: 'compose.yaml',
  [EnvironmentOrigin.IMAGE]: 'The image',
  [EnvironmentOrigin.SECRET]: 'Secrets',
}

const pointsOf = (samples: Sample[], value: (sample: Sample) => number) =>
  samples.filter((sample): sample is Sample & { time: Timestamp } => sample.time !== undefined).map((sample) => ({ time: sample.time, value: value(sample) }))

function Use({ name, limit }: { name: string; limit?: bigint }) {
  const samples = useCall(['samples', name], (signal) => api.listSamples({ container: name }, { signal }), { every: 60 })
  return (
    <Load from={samples}>
      {({ samples }) => (
        <div className="grid gap-5 md:grid-cols-2">
          <Chart title="CPU, of one core" points={pointsOf(samples, (sample) => sample.cpuPercent)} format={(value) => `${value.toFixed(1)} %`} />
          <Chart title="Memory" points={pointsOf(samples, (sample) => Number(sample.memoryBytes))} format={bytes} limit={limit ? Number(limit) : undefined} />
        </div>
      )}
    </Load>
  )
}

function Problem({ shown }: { shown: Shown }) {
  const { problem, workload, platform, container } = shown
  if (!problem) return null
  const action =
    problem.solution === ProblemSolution.CONFIGURATION && !platform && workload ? (
      <ButtonLink word="Change" to="/apps/$name/configuration" params={{ name: workload }} />
    ) : (
      <ButtonLink word="Open logs" to="/containers/$name/logs" params={{ name: container.name }} />
    )
  return (
    <Note title={problem.title} action={action}>
      {problem.text}
    </Note>
  )
}

export function ContainerOverviewPage() {
  return <ContainerPage>{(shown) => <Overview shown={shown} />}</ContainerPage>
}

function Overview({ shown }: { shown: Shown }) {
  const { container, workload, platform, isolation, mounts, networks, environment } = shown
  const passed = isolation.filter((check) => check.passed).length
  const editable = workload && !platform
  return (
    <>
      <Problem shown={shown} />
      <Use name={container.name} limit={container.memoryLimitBytes} />
      <div className="grid items-start gap-x-8 gap-y-6 md:grid-cols-2">
        <Section title="Runtime">
          <Facts
            facts={[
              ['Image', <span key="image" className="break-all">{container.image}<span className="text-muted block font-mono text-xs">{shown.imageDigest.slice(0, 19)}</span></span>],
              ['Vulnerabilities', <ContainerCounts key="vulnerabilities" containers={[container.name]} name={container.name} />],
              ['Started', shown.startTime ? when(shown.startTime) : 'Never'],
              ['Restarts', String(shown.restarts)],
              ['Starts again', restarts[shown.restartPolicy] ?? 'Never'],
              ['Memory limit', container.memoryLimitBytes ? bytes(container.memoryLimitBytes) : 'None'],
            ]}
          />
        </Section>
        <Section
          title="Isolation"
          note={`${passed} of ${count(isolation.length, 'check')} pass`}
          actions={editable && passed < isolation.length && <ButtonLink word="Edit compose.yaml" to="/apps/$name/compose" params={{ name: workload }} />}
        >
          <Lines>
            {isolation.map((check) => (
              <p key={check.title} className="flex items-center gap-3 px-4 py-2.5">
                <span className={check.passed ? 'text-good' : 'text-high'}>
                  <Icon name={check.passed ? 'check' : 'close'} size={15} />
                </span>
                {check.title}
              </p>
            ))}
          </Lines>
        </Section>
        <Section title="Volumes and folders">
          <Table
            label="Volumes and folders"
            rows={mounts}
            rowKey={(mount) => mount.target}
            empty="It keeps nothing outside of itself."
            columns={[
              { title: 'In the container', cell: (mount) => <span className="break-all">{mount.target}</span> },
              { title: 'On the node', cell: (mount) =>
                  mount.volume ? (
                    <Link to="/docker/volumes/$name" params={{ name: mount.volume }} className="link break-all">
                      {mount.volume}
                    </Link>
                  ) : (
                    <span className="break-all">{mount.path || 'In memory'}</span>
                  ) },
              { title: 'Access', cell: (mount) => (mount.readOnly ? 'read only' : 'read, write') },
            ]}
          />
        </Section>
        <Section title="Networks">
          <Table
            label="Networks"
            rows={networks}
            rowKey={(network) => network.name}
            empty="It is in no network."
            columns={[
              { title: 'Network', cell: (network) => network.name },
              { title: 'Address', cell: (network) => network.address || 'none' },
            ]}
          />
        </Section>
      </div>
      <Section title="Variables" note="Without their values">
        <Table
          label="Variables"
          rows={environment}
          rowKey={(variable) => variable.name}
          empty="It gets no variables."
          columns={[
            { title: 'Name', cell: (variable) => <span className="break-all">{variable.name}</span> },
            {
              title: 'Comes from',
              cell: (variable) =>
                variable.origin === EnvironmentOrigin.SECRET ? (
                  <Link to="/secrets" className="link">
                    Secrets
                  </Link>
                ) : (
                  origins[variable.origin]
                ),
            },
          ]}
        />
      </Section>
    </>
  )
}

export function ContainerLogsPage() {
  return <ContainerPage>{({ container }) => <ContainerLog name={container.name} containers={[container.name]} />}</ContainerPage>
}

export function ContainerTerminalPage() {
  return (
    <ContainerPage>
      {({ container }) => (
        <div className="card flex flex-col items-start gap-4 px-4 py-5 font-sans">
          <p>A terminal ends after 15 minutes at the latest. Everything it shows is kept in the history.</p>
          {runs(container) ? (
            <ChangeButton word="Open terminal" subject={`in ${container.name}`} change={{ case: 'openTerminal', value: { container: container.name } }} />
          ) : (
            <p className="text-muted">The container has to run first.</p>
          )}
        </div>
      )}
    </ContainerPage>
  )
}
