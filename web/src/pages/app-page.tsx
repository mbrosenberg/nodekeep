import { useParams } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { App } from '../gen/nodekeep/v1/app_pb'
import type { ScanTarget } from '../gen/nodekeep/v1/security_pb'
import type { Workload } from '../gen/nodekeep/v1/workload_pb'
import { useRunAbout } from '../runs'
import { ButtonLink, ChangeButton, LinkButton, ServerLink } from '../ui/action'
import { FactLine, Noted } from '../ui/fact-line'
import { count, milliseconds, onDay, when } from '../ui/format'
import type { Warning } from '../ui/mark'
import { Menu } from '../ui/menu'
import { Load, Note, Page, Tabs } from '../ui/parts'
import { closedBy, dataText, isUnreadable, lastBackup, riskOf, warningOfRisk, worstOf } from './app-facts'
import { AppMenu } from './app-menu'
import { mainOf, stateOfApp } from './app-row'
import { neededOf, powerOfApp } from './offers'
import { newest, newVersionOf } from './patches'
import { stateOfAddress } from './network-states'
import { Power } from './power'
import { RiskFact } from './risk'
import { addressOf, openTo } from './routes'
import { StateLine } from './state-line'
import { CheckVersions, UpdateButton } from './update'
import { useApp } from './use-app'
import { useBackups } from './use-backups'
import { useNetwork } from './use-network'
import { useGroups } from './use-people'
import { useSecrets } from './use-secrets'
import { useVolumeSizes } from './use-volume-sizes'
import { useWorkloads } from './use-workloads'
import { tagOf } from './versions'
import { useTargetsOf } from './vulnerabilities'

export interface ShownApp {
  app: App
  /** Its containers. Absent until they are loaded. */
  workload?: Workload
  /** What a scan knows about its images. */
  targets: ScanTarget[]
}

/** An app as an object: what it is, how it is, and all that belongs to it in tabs. */
export function AppPage({ tab, children }: { tab: AppTab; children: (shown: ShownApp) => ReactNode }) {
  const { name } = useParams({ strict: false }) as { name: string }
  const app = useApp(name)
  const workload = useWorkloads().data?.apps.find((app) => app.name === name)
  const targets = useTargetsOf(workload?.containers.map(({ name }) => name) ?? [])
  return <Load from={app}>{(app) => <Frame tab={tab} shown={{ app, workload, targets }}>{children({ app, workload, targets })}</Frame>}</Load>
}

const tabs = [
  { title: 'Overview', to: '/apps/$name' },
  { title: 'Security', to: '/apps/$name/security' },
  { title: 'Network', to: '/apps/$name/network' },
  { title: 'Data', to: '/apps/$name/data' },
  { title: 'Settings', to: '/apps/$name/settings' },
  { title: 'Logs', to: '/apps/$name/logs' },
  { title: 'History', to: '/apps/$name/history' },
] as const

type AppTab = (typeof tabs)[number]['title']

function Frame({ tab, shown, children }: { tab: AppTab; shown: ShownApp; children: ReactNode }) {
  const { app, workload } = shown
  const { name, title, routes } = app
  const about = { kind: SubjectKind.WORKLOAD, name }
  const marks = useTabMarks(shown)
  const power = workload && powerOfApp(workload)
  const [route] = routes
  // A run stops and starts the containers itself.
  const isLive = useRunAbout(about) !== undefined
  return (
    <Page
      title={title}
      tab={tab === 'Overview' ? undefined : tab}
      path={[{ title: 'Apps', link: { to: '/apps' } }]}
      about={about}
      state={<State shown={shown} />}
      notices={<Notices shown={shown} tab={tab} />}
      actions={
        <>
          {route && <ServerLink word="Open" href={addressOf(route.host)} label={`Open ${title}`} away className="max-md:flex-1" />}
          {power && !isLive && <Power part="row" subject={title} {...power} />}
          {power && !neededOf(power) && (
            <span data-takes className="contents">
              <UpdateButton subject={title} workload={name} containers={power.containers.map(({ name }) => name)} />
            </span>
          )}
          {workload && (
            <Menu label={title}>
              <AppMenu app={workload} />
            </Menu>
          )}
        </>
      }
    >
      <AppFacts shown={shown} />
      <Tabs label={title} current={tab} tabs={tabs.map(({ title, to }) => ({ title, link: { to, params: { name } } }))} markOf={(tab) => marks[tab]} />
      {children}
    </Page>
  )
}

function State({ shown: { app, workload, targets } }: { shown: ShownApp }) {
  const isLive = useRunAbout({ kind: SubjectKind.WORKLOAD, name: app.name }) !== undefined
  if (!workload) return null
  const { mark, text, more } = stateOfApp(workload)
  const main = mainOf(workload)
  const version = main && tagOf(main.image)
  const service = app.composition?.services.find(({ container }) => container === main?.name)
  // While it starts with another version, the one of before still runs.
  const since = service && tagOf(service.image) === version ? service.sinceTime : undefined
  const update = newest(targets.flatMap(({ update }) => update ?? [])).find(({ target }) => targets.some(({ id, containers }) => id === target && main && containers.includes(main.name)))
  return <StateLine mark={mark} text={text} more={mark === 'off' ? more : undefined} version={version} since={since && onDay(since).replace(/^on /, '')} isLive={isLive} update={update} />
}

interface Notice {
  key: string
  mark: Warning | 'better'
  title: string
  rest?: string
  text?: ReactNode
  action?: ReactNode
}

/** What somebody should know about the app, the worst first. What a tab shows itself is not there. */
function noticesOf({ app, workload, targets }: ShownApp, tab: AppTab): Notice[] {
  const { name, title, composition, source, sourceChange, databases } = app
  const all: Notice[] = []
  const { interruption } = workload ?? {}
  if (composition?.error) all.push({ key: 'compose', mark: 'wrong', title: 'Its compose.yaml cannot be used', text: composition.error, action: <ButtonLink word="Change" label={`Change the compose.yaml of ${title}`} to="/apps/$name/compose" params={{ name }} /> })
  if (interruption) {
    all.push({
      key: 'interruption',
      mark: 'wrong',
      title: interruption.incomplete ? `${title} stays stopped, because its data may be incomplete` : `${title} is not repaired yet`,
      text: (
        <>
          “{interruption.runTitle}” did not finish. {interruption.problem}
          {interruption.nextTime && ` Nodekeep tries again ${when(interruption.nextTime)}.`}
          {interruption.incomplete && ' If you start it before, it goes on with what is there, and Nodekeep does not repair it any more.'}
        </>
      ),
      action: <ChangeButton word="Try again" subject={`to repair ${title}`} change={{ case: 'repairWorkload', value: { workload: name } }} />,
    })
  } else if (workload?.problem) {
    all.push({
      key: 'problem',
      mark: 'wrong',
      title: `${title} does not work`,
      text: workload.problem,
      action: workload.waitsForDisk ? <ButtonLink word="Show" label="Show the disks" to="/storage" /> : tab !== 'Logs' && <ButtonLink word="Show log" to="/apps/$name/logs" params={{ name }} />,
    })
  }
  const doubted = targets.find(({ update }) => update?.doubt)?.update
  if (doubted && tab !== 'Security') all.push({ key: 'doubt', mark: 'wrong', title: `${newVersionOf(doubted)}, but may be from somebody else`, action: <ButtonLink word="Show" label={`Show the new version of ${title}`} to="/apps/$name/security" params={{ name }} /> })
  for (const { container, title: database, lastFixTime, newer, looked } of databases) {
    if (!lastFixTime || tab === 'Data') continue
    all.push({
      key: `database ${container}`,
      mark: 'look',
      title: `${database} gets no more security fixes`,
      text: `Its last version came ${onDay(lastFixTime)}.`,
      action: newer ? <ButtonLink word="Update" label={`Update the database ${container}`} to="/apps/$name/database" params={{ name }} search={{ container }} kind="outlined" /> : !looked && <CheckVersions containers={[container]} />,
    })
  }
  if (source && sourceChange) {
    all.push({
      key: 'source',
      mark: 'better',
      title: 'compose.yaml has changed',
      rest: `in ${source.repository}: ${count(sourceChange.changes.length, 'line')} ${sourceChange.changes.length === 1 ? 'differs' : 'differ'}.`,
      text: tab === 'Settings' && `${title} goes on with its own file until you save another one.`,
      action: <ButtonLink word="Show" label="Show the new compose.yaml" to="/apps/$name/compose" params={{ name }} search={{ repository: true }} />,
    })
  }
  return all
}

/** How many of them there are at once. */
const most = 2

function Notices({ shown, tab }: { shown: ShownApp; tab: AppTab }) {
  const [isOpen, setOpen] = useState(false)
  const isLive = useRunAbout({ kind: SubjectKind.WORKLOAD, name: shown.app.name }) !== undefined
  // While a run changes it, advice can wait.
  const all = noticesOf(shown, tab).filter(({ mark }) => !isLive || mark !== 'better')
  if (all.length === 0) return null
  const rest = all.length - most
  return (
    <>
      {all.slice(0, isOpen || rest === 1 ? undefined : most).map(({ key, mark, title, rest, text, action }) => (
        <Note key={key} inline mark={mark} title={title} rest={rest} action={action}>
          {text}
        </Note>
      ))}
      {rest > 1 && !isOpen && (
        <span className="pl-[18px]">
          <LinkButton onClick={() => setOpen(true)}>and {rest} more</LinkButton>
        </span>
      )}
    </>
  )
}

function AppFacts({ shown: { app, targets } }: { shown: ShownApp }) {
  const { name, title, routes, volumes } = app
  const params = { name }
  const addresses = useNetwork().data?.addresses
  const groups = useGroups().data?.groups
  const backups = useBackups().data
  const sizes = useVolumeSizes(name).data?.sizes
  const [route] = routes
  const answer = addresses?.find((address) => address.route?.host === route?.host)?.answerTime
  const found = riskOf(targets)
  const backup = backups && lastBackup(backups.items.find((item) => item.name === name), backups.target !== undefined)
  const scan = targets.flatMap(({ scanTime }) => scanTime ?? [])[0]
  const others = routes.length - 1
  return (
    <FactLine
      label={`About ${title}`}
      facts={[
        {
          label: 'Address',
          value: route ? <span className="type-mono font-normal">{route.host}</span> : 'None',
          ...(route ? { href: addressOf(route.host) } : { link: { to: '/apps/$name/network', params } }),
          more: route ? [answer && `Answers in ${milliseconds(answer)}`, others > 0 && `${count(others, 'more address', 'more addresses')}`].filter(Boolean).join(', ') || 'No answer yet' : 'Nobody can open it',
        },
        {
          label: 'Open to',
          value: route ? openTo(routes, groups) : 'Nobody',
          link: { to: '/apps/$name/network', params },
          more: route && (routes.some(({ internet }) => internet) ? 'Also from the internet' : 'From home only'),
        },
        {
          label: 'Security',
          value: !found ? 'Not scanned' : found.cves === 0 ? 'No CVE' : <RiskFact {...found} />,
          link: { to: '/apps/$name/security', params },
          more: closedBy(targets.flatMap(({ update }) => update ?? []), found?.cves ?? 0) || (scan && `Scanned ${when(scan)}`),
        },
        {
          label: 'Data',
          value: isUnreadable(app) ? 'Unknown' : dataText(volumes, sizes),
          link: { to: '/apps/$name/data', params },
          more: backup?.mark ? <Noted mark={backup.mark}>{backup.text}</Noted> : backup?.text,
        },
      ]}
    />
  )
}

/** In which tabs something is not as it should be. */
function useTabMarks({ app, workload, targets }: ShownApp): Partial<Record<string, Warning>> {
  const backups = useBackups().data
  const addresses = useNetwork().data?.addresses.filter(({ route }) => route?.app === app.name) ?? []
  const secrets = useSecrets().data?.secrets ?? []
  const item = backups?.items.find(({ name }) => name === app.name)
  return {
    Security: targets.some(({ update }) => update?.doubt) ? 'wrong' : warningOfRisk(riskOf(targets)?.risk),
    Network: workload && worstOf(addresses.flatMap((address) => [stateOfAddress(address, [workload]).mark, address.tunnelTime || address.containerTime ? 'look' : undefined])),
    Data: worstOf([backups && lastBackup(item, backups.target !== undefined).mark, app.databases.some(({ lastFixTime }) => lastFixTime) ? 'look' : undefined]),
    Settings: app.composition?.error ? 'wrong' : secrets.some(({ path, outdatedContainers }) => path === `apps/${app.name}` && outdatedContainers.length > 0) ? 'look' : undefined,
  }
}

