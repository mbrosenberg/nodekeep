import { Link, type LinkProps } from '@tanstack/react-router'
import { api, Topic, useCall } from '../api'
import type { GetBackupsResponse } from '../gen/nodekeep/v1/backup_pb'
import type { GetFirewallResponse } from '../gen/nodekeep/v1/firewall_pb'
import type { GetSecuritySummaryResponse } from '../gen/nodekeep/v1/security_pb'
import type { ListWorkloadsResponse } from '../gen/nodekeep/v1/workload_pb'
import { ButtonLink } from '../ui/action'
import { count, number, when } from '../ui/format'
import { Empty, Load, Page, Rows, Section } from '../ui/parts'
import { Mark, type MarkKind } from '../ui/mark'
import { stateOf } from './container-state'
import { FirstSteps } from './first-steps'
import { hardware } from './health'
import { HealthNotes } from './health-notes'
import { keyOf } from './entry-key'
import { Entry } from './history'
import { MovedNote } from './moved-note'
import { NewerNote } from './release'
import { RestartNote } from './restart-note'
import { markOfRisk } from './risk-look'
import { Usage } from './usage'
import { newestOf, testedOf, useBackups } from './use-backups'
import { useFirewall } from './use-firewall'
import { useHealth } from './use-health'
import { useNode } from './use-node'
import { allContainers, useWorkloads } from './use-workloads'
import { useSecuritySummary } from './vulnerabilities'

export function OverviewPage() {
  const node = useNode().data
  return (
    <Page title="Overview" text={node && `${window.location.hostname} on ${node.hostName}.`}>
      <NewerNote />
      <MovedNote />
      <HealthNotes />
      <FirstSteps />
      <RestartNote />
      <Strip />
      <Usage limit={node?.memoryBytes} />
      <Changes />
    </Page>
  )
}

interface Fact {
  value: string
  text: string
  mark?: MarkKind
}

function Strip() {
  const workloads = useWorkloads().data
  const security = useSecuritySummary().data
  const firewall = useFirewall().data
  const backups = useBackups().data
  const health = useHealth().data
  const state = health && hardware(health.problems)
  return (
    <div className="border-rule-2 grid grid-cols-2 gap-x-6 border-y md:grid-cols-3 xl:grid-cols-6">
      <Tile title="Containers" link={{ to: '/apps' }} fact={workloads && containers(workloads)} />
      <Tile title="Risk" link={{ to: '/security' }} fact={security && risk(security)} />
      <Tile title="Patches" link={{ to: '/security/patches' }} fact={security && patches(security)} />
      <Tile title="Firewall" link={{ to: '/network/firewall' }} fact={firewall && wall(firewall)} />
      <Tile title="Last backup" link={{ to: '/backups' }} fact={backups && lastBackup(backups)} />
      <Tile title="Hardware" link={state?.link ?? { to: '/nodes' }} fact={state} />
    </div>
  )
}

function Tile({ title, link, fact }: { title: string; link: LinkProps; fact?: Fact }) {
  return (
    <Link {...link} className="group flex flex-col gap-1 py-4">
      <span className="type-small text-bone-3 group-hover:text-bone-1">{title}</span>
      <span className="type-figure-small flex items-center gap-2">
        {fact?.mark && <Mark kind={fact.mark} />}
        {fact?.value ?? '…'}
      </span>
      <span className="type-small text-bone-3">{fact?.text}</span>
    </Link>
  )
}

function containers(workloads: ListWorkloadsResponse): Fact {
  const all = allContainers(workloads)
  const broken = [
    ...[...workloads.platform, ...workloads.apps].filter(({ problem }) => problem).map(({ title }) => title),
    ...workloads.unmanaged.filter((container) => stateOf(container).mark === 'wrong').map(({ name }) => name),
  ]
  const stopped = all.filter((container) => stateOf(container).mark === 'off').length
  return {
    value: `${all.length - stopped} of ${all.length}`,
    text: broken[0] ? `${broken[0]}${broken.length > 1 ? ` and ${broken.length - 1} more do` : ' does'} not work` : stopped > 0 ? `${stopped} stopped` : 'All of them run',
    mark: broken.length > 0 ? 'wrong' : undefined,
  }
}

function risk({ totals, scanTime }: GetSecuritySummaryResponse): Fact {
  if (!scanTime || !totals) return { value: 'Unknown', text: 'Nobody has looked yet' }
  return {
    value: `${totals.risk} of 100`,
    text: `${count(totals.vulnerabilities, 'CVE')}, ${number(totals.fixable)} with a patch`,
    mark: markOfRisk(totals.risk),
  }
}

function patches({ nodePatches, containerPatches, scanTime }: GetSecuritySummaryResponse): Fact {
  if (!scanTime) return { value: 'Unknown', text: 'Nobody has looked yet' }
  const all = nodePatches + containerPatches
  return { value: String(all), text: all === 0 ? 'Everything is up to date' : `${nodePatches} for the node, ${containerPatches} for containers` }
}

function wall({ on, refused }: GetFirewallResponse): Fact {
  if (!on) return { value: 'Off', text: 'Every open port can be reached', mark: 'look' }
  return { value: 'On', text: refused.length === 0 ? 'Nobody was refused today' : `${count(refused.length, 'visitor')} refused today` }
}

function lastBackup(backups: GetBackupsResponse): Fact {
  if (!backups.target) return { value: 'None', text: 'Choose where backups go', mark: 'look' }
  const newest = newestOf(backups.items)
  const value = newest?.createTime ? when(newest.createTime) : 'None'
  const failed = backups.items.find((item) => item.problem)
  // The test of one item says nothing about the others.
  const broken = backups.items.find((item) => testedOf([item])?.testProblem)
  if (backups.problem) return { value, text: 'They cannot be read', mark: 'wrong' }
  if (failed) return { value, text: `The one of ${failed.title} has failed`, mark: 'wrong' }
  if (backups.second?.problem) return { value, text: 'The copies are not up to date', mark: 'wrong' }
  if (broken) return { value, text: `The one of ${broken.title} cannot be restored`, mark: 'wrong' }
  const overdue = backups.items.find((item) => item.overdue)
  if (overdue) return { value, text: `The one of ${overdue.title} is too old`, mark: 'look' }
  if (!newest?.createTime) return { value: 'None', text: 'The first one is tonight', mark: 'look' }
  return { value, text: testedOf(backups.items) ? 'A restore was tested' : 'Not tested yet' }
}

function Changes() {
  // Not below 'history', where the second part is what somebody searches for.
  const history = useCall(['latest-history'], (signal) => api.listHistory({ pageSize: 6 }, { signal }), { topics: [Topic.RUNS] })
  return (
    <Section title="What changed" actions={<ButtonLink word="Show all" label="Show the whole history" to="/history" />}>
      <Load from={history}>{({ entries }) => (entries.length === 0 ? <Empty>Nothing yet.</Empty> : <Rows label="What changed">{entries.map((entry) => <Entry key={keyOf(entry)} entry={entry} dated />)}</Rows>)}</Load>
    </Section>
  )
}
