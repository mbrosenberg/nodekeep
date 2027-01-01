import { Link, useParams } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { api, messageOf, Topic, useCall } from '../api'
import { type Run, SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { EnvironmentOrigin, type GetContainerResponse, ProblemSolution } from '../gen/nodekeep/v1/container_pb'
import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { isAbout, useActivity } from '../runs'
import { Button, ButtonLink, ChangeButton } from '../ui/action'
import { bytes, count, nameOf, when } from '../ui/format'
import { LazyTerminal } from '../ui/lazy-terminal'
import { LiveLog } from '../ui/live-log'
import { useNotice } from '../ui/notice-context'
import { Facts, Item, Line, Load, LongName, Note, Page, Rows, Section, Status, Table, Tabs } from '../ui/parts'
import { pathOf } from './container-path'
import { runs, stateOf } from './container-state'
import { OpenBao } from './openbao'
import { Power } from './power'
import { PlaceRisk } from './severity'
import { ChangeVersion, NewestVersion, UpdateButton } from './update'
import { Usage } from './usage'
import { useSession } from './use-session'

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
        const { container, workload, platform, canStop } = shown
        const state = stateOf(container)
        const power = { single: true, subject: name, workload, containers: [container], canStop }
        return (
          <Page
            title={name}
            path={pathOf(shown)}
            about={{ kind: SubjectKind.CONTAINER, name: name }}
            status={<Status mark={state.mark}>{state.text}</Status>}
            text={container.image}
            actions={
              <>
                {workload && <UpdateButton subject={name} workload={workload} containers={[name]} service={platform ? undefined : shown.service} />}
                {!workload && <ButtonLink word="Take over" to="/add-app" search={{ container: name }} />}
                <Power part="first" {...power} />
              </>
            }
            more={
              <>
                <ChangeButton word="Scan" subject={name} change={{ case: 'scan', value: { targets: [container.image] } }} />
                <Power part="others" {...power} />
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

function Problem({ shown }: { shown: Shown }) {
  const { problem, workload, platform, container } = shown
  if (!problem) return null
  const action =
    problem.solution === ProblemSolution.STORAGE ? (
      <ButtonLink word="Show" label="Show the disks" to="/storage" />
    ) : problem.solution === ProblemSolution.CONFIGURATION && !platform && workload ? (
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
      {platform && workload === 'openbao' && <OpenBao />}
      <Usage containers={[container.name]} limit={container.memoryLimitBytes} />
      <div className="mt-4 grid items-start gap-x-10 gap-y-10 md:grid-cols-2">
        <Section title="Runtime">
          <Facts
            facts={[
              ['Image', <span key="image"><LongName>{container.image}</LongName><span className="text-bone-3 block type-mono-small">{shown.imageDigest.slice(0, 19)}</span></span>],
              ...(workload ? [['Newest version', <span key="version" className="flex flex-wrap items-center justify-between gap-3"><NewestVersion workload={workload} container={container.name} /><ChangeVersion workload={workload} container={container.name} /></span>] as [string, ReactNode]] : []),
              ['Vulnerabilities', <PlaceRisk key="vulnerabilities" name={container.name} where={`container/${container.name}`} />],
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
          <Rows>
            {isolation.map((check) => (
              <Line key={check.title} mark={check.passed ? 'good' : 'better'} className="py-2.5">
                {check.title}
              </Line>
            ))}
          </Rows>
        </Section>
        <Section title="Volumes and folders">
          <Table
            label="Volumes and folders"
            rows={mounts}
            rowKey={(mount) => mount.target}
            empty="It keeps nothing outside of itself."
            columns={[
              { title: 'In the container', cell: (mount) => <span className="type-mono break-all">{mount.target}</span> },
              { title: 'On the node', cell: (mount) =>
                  mount.volume ? (
                    <Link to="/storage/files" search={{ volume: mount.volume }} className="link type-mono break-all">
                      {mount.volume}
                    </Link>
                  ) : (
                    <span className={`${mount.path ? 'type-mono' : ''} break-all`}>{mount.path || 'In memory'}</span>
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
              { title: 'Network', cell: (network) => <LongName>{network.name}</LongName> },
              { title: 'Address', cell: (network) => (network.address ? <LongName>{network.address}</LongName> : 'none') },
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
            { title: 'Name', cell: (variable) => <span className="type-mono break-all">{variable.name}</span> },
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
  return <ContainerPage>{({ container }) => <LiveLog name={container.name} from={{ containers: [container.name] }} />}</ContainerPage>
}

export function ContainerTerminalPage() {
  return <ContainerPage>{({ container }) => <ContainerTerminal container={container} />}</ContainerPage>
}

function ContainerTerminal({ container }: { container: Container }) {
  const about = { kind: SubjectKind.CONTAINER, name: container.name }
  const { running } = useActivity()
  const user = useSession().data?.user?.name
  const open = running.find((run) => run.terminal && isAbout(run, about))
  const notice = useNotice()
  const end = (run: Run) => api.cancelRun({ runId: run.id }).catch((error: unknown) => notice(messageOf(error)))
  // Nobody else may see what somebody does there.
  const isOwn = open && nameOf(open.actor) === user
  return (
    <>
      <Item
        title={isOwn ? 'The terminal is open' : open ? `${nameOf(open.actor)} has a terminal open` : 'No terminal is open'}
        action={
          isOwn ? (
            <Button word="End" label="End the terminal" onClick={() => void end(open)} />
          ) : (
            runs(container) && <ChangeButton word="Open terminal" subject={`in ${container.name}`} change={{ case: 'openTerminal', value: { container: container.name } }} />
          )
        }
      >
        {runs(container) ? 'It ends after 15 minutes at the latest. Everything it shows is kept in the history.' : 'The container has to run first.'}
      </Item>
      {isOwn && <LazyTerminal key={open.id} run={open.id} />}
    </>
  )
}
