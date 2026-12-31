import { Link, type LinkProps } from '@tanstack/react-router'
import { api, Topic, useCall } from '../api'
import type { GetBackupsResponse } from '../gen/nodekeep/v1/backup_pb'
import type { GetFirewallResponse } from '../gen/nodekeep/v1/firewall_pb'
import type { GetSecuritySummaryResponse } from '../gen/nodekeep/v1/security_pb'
import type { ListWorkloadsResponse } from '../gen/nodekeep/v1/workload_pb'
import { ButtonLink } from '../ui/action'
import { count, number, when } from '../ui/format'
import { Empty, Load, Page, Section } from '../ui/parts'
import type { Tone } from '../ui/tone'
import { toneTexts } from '../ui/tone'
import { stateOf } from './container-state'
import { Exposure } from './exposure'
import { FirstSteps } from './first-steps'
import { hardware } from './health'
import { HealthNotes } from './health-notes'
import { Entry } from './history'
import { MovedNote } from './moved-note'
import { RestartNote } from './restart-note'
import { toneOfRisk } from './risk-look'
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
    <Page title="Overview">
      <MovedNote />
      <HealthNotes />
      <FirstSteps />
      <RestartNote />
      <Strip />
      <Exposure />
      <Usage limit={node?.memoryBytes} />
      <Changes />
    </Page>
  )
}

interface Fact {
  value: string
  text: string
  tone?: Tone
}

function Strip() {
  const workloads = useWorkloads().data
  const security = useSecuritySummary().data
  const firewall = useFirewall().data
  const backups = useBackups().data
  const health = useHealth().data
  const state = health && hardware(health.problems)
  return (
    <div className="card grid grid-cols-2 md:grid-cols-3 xl:grid-cols-6">
      <Tile title="Containers" link={{ to: '/apps' }} fact={workloads && containers(workloads)} />
      <Tile title="Risk" link={{ to: '/security' }} fact={security && risk(security)} />
      <Tile title="Patches" link={{ to: '/security/patches' }} fact={security && patches(security)} />
      <Tile title="Firewall" link={{ to: '/firewall' }} fact={firewall && wall(firewall)} />
      <Tile title="Last backup" link={{ to: '/backups' }} fact={backups && lastBackup(backups)} />
      <Tile title="Hardware" link={state?.link ?? { to: '/nodes' }} fact={state} />
    </div>
  )
}

function Tile({ title, link, fact }: { title: string; link: LinkProps; fact?: Fact }) {
  return (
    <Link {...link} className="border-line hover:bg-raised -mt-px -ml-px flex min-h-26 flex-col gap-0.5 border-t border-l px-4 py-3">
      <span className="text-muted text-xs">{title}</span>
      <span className={`font-sans text-xl font-semibold ${fact?.tone ? toneTexts[fact.tone] : ''}`}>{fact?.value ?? '…'}</span>
      <span className="text-muted text-xs">{fact?.text}</span>
    </Link>
  )
}

function containers(workloads: ListWorkloadsResponse): Fact {
  const all = allContainers(workloads)
  const broken = [
    ...[...workloads.platform, ...workloads.apps].filter(({ problem }) => problem).map(({ title }) => title),
    ...workloads.unmanaged.filter((container) => stateOf(container).tone === 'critical').map(({ name }) => name),
  ]
  const stopped = all.filter((container) => stateOf(container).tone === 'muted').length
  return {
    value: `${all.length - stopped} of ${all.length}`,
    text: broken[0] ? `${broken[0]}${broken.length > 1 ? ` and ${broken.length - 1} more do` : ' does'} not work` : stopped > 0 ? `${stopped} stopped` : 'All of them run',
    tone: broken.length > 0 ? 'critical' : undefined,
  }
}

function risk({ totals, scanTime }: GetSecuritySummaryResponse): Fact {
  if (!scanTime || !totals) return { value: 'Unknown', text: 'Nobody has looked yet' }
  return {
    value: `${totals.risk} of 100`,
    text: `${count(totals.vulnerabilities, 'CVE')}, ${number(totals.fixable)} with a patch`,
    tone: toneOfRisk(totals.risk),
  }
}

function patches({ nodePatches, containerPatches, scanTime }: GetSecuritySummaryResponse): Fact {
  if (!scanTime) return { value: 'Unknown', text: 'Nobody has looked yet' }
  const all = nodePatches + containerPatches
  return { value: String(all), text: all === 0 ? 'Everything is up to date' : `${nodePatches} for the node, ${containerPatches} for containers` }
}

function wall({ on, refused }: GetFirewallResponse): Fact {
  if (!on) return { value: 'Off', text: 'Every open port can be reached', tone: 'high' }
  return { value: 'On', text: refused.length === 0 ? 'Nobody was refused today' : `${count(refused.length, 'visitor')} refused today` }
}

function lastBackup(backups: GetBackupsResponse): Fact {
  if (!backups.target) return { value: 'None', text: 'Choose where backups go', tone: 'high' }
  const newest = newestOf(backups.items)
  const value = newest?.createTime ? when(newest.createTime) : 'None'
  const failed = backups.items.find((item) => item.problem)
  // The test of one item says nothing about the others.
  const broken = backups.items.find((item) => testedOf([item])?.testProblem)
  if (backups.problem) return { value, text: 'They cannot be read', tone: 'critical' }
  if (failed) return { value, text: `The one of ${failed.title} has failed`, tone: 'critical' }
  if (backups.second?.problem) return { value, text: 'The copies are not up to date', tone: 'critical' }
  if (broken) return { value, text: `The one of ${broken.title} cannot be restored`, tone: 'critical' }
  const overdue = backups.items.find((item) => item.overdue)
  if (overdue) return { value, text: `The one of ${overdue.title} is too old`, tone: 'high' }
  if (!newest?.createTime) return { value: 'None', text: 'The first one is tonight', tone: 'high' }
  return { value, text: testedOf(backups.items) ? 'A restore was tested' : 'Not tested yet' }
}

function Changes() {
  // Not below 'history', where the second part is what somebody searches for.
  const history = useCall(['latest-history'], (signal) => api.listHistory({ pageSize: 6 }, { signal }), { topics: [Topic.RUNS] })
  return (
    <Section title="What changed" actions={<ButtonLink word="Show all" label="Show the whole history" to="/history" />}>
      <Load from={history}>{({ entries }) => (entries.length === 0 ? <Empty>Nothing yet.</Empty> : <ul className="card">{entries.map((entry, index) => <Entry key={index} entry={entry} dated />)}</ul>)}</Load>
    </Section>
  )
}
