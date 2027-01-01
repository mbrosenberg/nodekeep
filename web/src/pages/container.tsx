import { Link, Navigate, Outlet, useParams } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { type Run, SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { EnvironmentOrigin, ProblemSolution } from '../gen/nodekeep/v1/container_pb'
import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { terminalIn, useActivity, useRunAbout } from '../runs'
import { Button, ButtonLink, ChangeButton } from '../ui/action'
import { bytes, count, lately, nameOf, when } from '../ui/format'
import { LazyTerminal } from '../ui/lazy-terminal'
import { LiveLog } from '../ui/live-log'
import { Menu } from '../ui/menu'
import { Facts, Item, Line, Load, LongName, Note, Page, Rows, Section, Tabs } from '../ui/parts'
import { RowContext } from '../ui/row-context'
import { Table } from '../ui/table'
import { useRunControl } from '../ui/run-control'
import { pathOf } from './container-path'
import { runs, stateOf } from './container-state'
import { OpenBao } from './openbao'
import { targetsOf } from './patches'
import { Power } from './power'
import { Place } from './security-place'
import { PlaceRisk } from './severity'
import { StateLine } from './state-line'
import { ChangeVersion, CheckVersions, NewestVersion, UpdateButton } from './update'
import { Usage } from './usage'
import { type ShownContainer, useContainer } from './use-container'
import { useSession } from './use-session'
import { newestVersionOf, tagOf } from './versions'
import { useSecurity, useTargetsOf } from './vulnerabilities'

const aboutOf = ({ container: { name }, workload }: ShownContainer) => ({ kind: SubjectKind.CONTAINER, name, workload })

/** What makes no sense while a run stops and starts the container itself. */
function NotLive({ shown, children }: { shown: ShownContainer; children: ReactNode }) {
  return useRunAbout(aboutOf(shown)) === undefined && children
}

function ContainerPage({ tab, children }: { tab: string; children: (shown: ShownContainer) => ReactNode }) {
  const { name } = useParams({ strict: false }) as { name: string }
  return (
    <Load from={useContainer(name)}>
      {(shown) => {
        const { container, workload, workloadTitle, platform, canStop } = shown
        const title = platform ? workloadTitle : name
        const power = { single: true, subject: title, workload, containers: [container], canStop }
        const params = { name }
        return (
          <Page
            title={title}
            tab={tab === 'Overview' ? undefined : tab}
            path={pathOf(shown)}
            about={aboutOf(shown)}
            state={<State shown={shown} />}
            notices={
              <NotLive shown={shown}>
                <Problem shown={shown} />
              </NotLive>
            }
            actions={
              <>
                <NotLive shown={shown}>
                  <Power part="row" {...power} />
                </NotLive>
                {workload ? <span data-takes className="contents"><UpdateButton subject={title} workload={workload} containers={[name]} service={platform ? undefined : shown.service} /></span> : <ButtonLink word="Take over" to="/add-app" search={{ container: name }} />}
                <Menu label={title}>
                  <Power part="menu" {...power} />
                  <CheckVersions containers={[name]} of={title} />
                  <ChangeButton word="Scan" subject={title} change={{ case: 'scan', value: { targets: [container.image] } }} />
                </Menu>
              </>
            }
          >
            <Tabs
              label={title}
              current={tab}
              tabs={[
                { title: 'Overview', link: { to: '/containers/$name', params } },
                // An app has that for all of its containers, in a tab of its own.
                ...(workload && !platform ? [] : [{ title: 'Security', link: { to: '/containers/$name/security', params } as const }]),
                { title: 'Logs', link: { to: '/containers/$name/logs', params } },
                { title: 'Terminal', link: { to: '/containers/$name/terminal', params } },
              ]}
            />
            {children(shown)}
          </Page>
        )
      }}
    </Load>
  )
}

function State({ shown }: { shown: ShownContainer }) {
  const { container, startTime } = shown
  const isLive = useRunAbout(aboutOf(shown)) !== undefined
  const { mark, text } = stateOf(container)
  const [target] = useTargetsOf([container.name])
  return <StateLine mark={mark} text={text} version={tagOf(container.image)} since={mark === 'good' && !isLive && startTime ? lately(startTime) : undefined} isLive={isLive} update={target?.update} />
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

function Problem({ shown }: { shown: ShownContainer }) {
  const { problem, workload, platform, container } = shown
  if (!problem) return null
  const action =
    problem.solution === ProblemSolution.STORAGE ? (
      <ButtonLink word="Show" label="Show the disks" to="/storage" />
    ) : problem.solution === ProblemSolution.CONFIGURATION && !platform && workload ? (
      <ButtonLink word="Change" to="/apps/$name/settings" params={{ name: workload }} />
    ) : (
      <ButtonLink word="Show log" to="/containers/$name/logs" params={{ name: container.name }} />
    )
  return (
    <Note inline title={problem.title} action={action}>
      {problem.text}
    </Note>
  )
}

export function ContainerOverviewPage() {
  return <ContainerPage tab="Overview">{(shown) => <Overview shown={shown} />}</ContainerPage>
}

function Overview({ shown }: { shown: ShownContainer }) {
  const { container, workload, platform, isolation, mounts, networks, environment } = shown
  const passed = isolation.filter((check) => check.passed).length
  const editable = workload && !platform
  const [target] = useTargetsOf([container.name])
  // Nobody asks a registry about the image of Nodekeep itself. The list of the platform has its version.
  const hasVersions = workload && (!target || target.versionCheck)
  return (
    <>
      {platform && workload === 'openbao' && <OpenBao />}
      <Usage containers={[container.name]} limit={container.memoryLimitBytes} />
      <div className="mt-4 grid items-start gap-x-10 gap-y-10 md:grid-cols-2">
        <Section title="Runtime">
          <Facts
            facts={[
              ['Image', <span key="image"><LongName>{container.image}</LongName><span className="text-bone-3 block type-mono-small">{shown.imageDigest.slice(0, 19)}</span></span>],
              ...(hasVersions ? [['Newest version', <NewestVersion key="version" workload={workload} container={container.name} />, <VersionAction key="change" shown={shown} />] satisfies [string, ReactNode, ReactNode]] : []),
              ['Risk', <PlaceRisk key="risk" name={container.name} where={`container/${container.name}`} />],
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
          actions={editable && passed < isolation.length && <ButtonLink word="Change" label={`Change the compose.yaml of ${shown.workloadTitle}`} to="/apps/$name/compose" params={{ name: workload }} />}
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
                    <Link to="/storage/files" search={{ volume: mount.volume }} className="link target type-mono break-all">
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
                  <Link {...(editable ? { to: '/apps/$name/settings', params: { name: workload }, hash: 'secrets' } : { to: '/secrets' })} className="link target">
                    Secrets
                  </Link>
                ) : (
                  origins[variable.origin]
                ),
            },
          ]}
        />
      </Section>
      <Outlet />
    </>
  )
}

/** Another version of the image, or of the data too if that does not fit. Nodekeep chooses those of the platform. */
function VersionAction({ shown: { workload, platform, container } }: { shown: ShownContainer }) {
  const [target] = useTargetsOf([container.name])
  const remedy = target && newestVersionOf(target, workload)?.remedy
  return (
    <>
      {remedy !== 'tag' && <ChangeVersion workload={workload} container={container.name} />}
      {!platform && remedy !== 'token' && <ButtonLink word="Change" label={`Change the version of ${container.name}`} to="/containers/$name/version" params={{ name: container.name }} resetScroll={false} />}
    </>
  )
}

/** What a scan has found in the image of a container that belongs to no app. */
export function ContainerSecurityPage() {
  const security = useSecurity()
  return (
    <ContainerPage tab="Security">
      {({ container: { name }, workload, platform }) =>
        workload && !platform ? (
          <Navigate to="/apps/$name/security" params={{ name: workload }} replace />
        ) : (
          <RowContext value>
            <Load from={security}>{(data) => <Place data={data} targets={targetsOf(data.targets, [name])} />}</Load>
          </RowContext>
        )
      }
    </ContainerPage>
  )
}

export function ContainerLogsPage() {
  return <ContainerPage tab="Logs">{({ container }) => <LiveLog name={container.name} from={{ containers: [container.name] }} />}</ContainerPage>
}

export function ContainerTerminalPage() {
  return <ContainerPage tab="Terminal">{({ container }) => <ContainerTerminal container={container} />}</ContainerPage>
}

function ContainerTerminal({ container }: { container: Container }) {
  const { running } = useActivity()
  const user = useSession().data?.user?.name
  const { cancel } = useRunControl()
  // Nobody else may see what somebody does there.
  const isOf = (run: Run) => nameOf(run.actor) === user
  const open = terminalIn(running, container.name, isOf)
  const isOwn = open && isOf(open)
  return (
    <>
      <Item
        title={isOwn ? 'The terminal is open' : open ? `${nameOf(open.actor)} has a terminal open` : 'No terminal is open'}
        action={
          isOwn ? (
            <Button word="End" label="End the terminal" onClick={() => cancel(open.id)} />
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
