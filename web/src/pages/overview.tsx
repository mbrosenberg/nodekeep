import { Link, type LinkProps } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { api, Topic, useCall } from '../api'
import type { GetBackupsResponse } from '../gen/nodekeep/v1/backup_pb'
import type { GetFirewallResponse } from '../gen/nodekeep/v1/firewall_pb'
import { type ListVulnerabilitiesResponse, PatchKind } from '../gen/nodekeep/v1/security_pb'
import type { ListWorkloadsResponse } from '../gen/nodekeep/v1/workload_pb'
import { ButtonLink } from '../ui/action'
import { count, sum, when } from '../ui/format'
import { Empty, Load, Page, Section, type Tone } from '../ui/parts'
import { stateOf } from './container-state'
import { Exposure } from './exposure'
import { FirstSteps } from './first-steps'
import { Entry } from './history'
import { RestartNote } from './restart-note'
import { Usage } from './usage'
import { newestOf, testedOf, useBackups } from './use-backups'
import { useFirewall } from './use-firewall'
import { useNode } from './use-node'
import { useWorkloads } from './use-workloads'
import { useSecurity } from './vulnerabilities'

export function OverviewPage() {
  const node = useNode().data
  return (
    <Page title="Overview">
      <FirstSteps />
      <RestartNote />
      <Strip />
      <Exposure />
      <Section title="Load" note="Last 24 hours">
        <Usage limit={node?.memoryBytes} />
      </Section>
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
  const security = useSecurity().data
  const firewall = useFirewall().data
  const backups = useBackups().data
  return (
    <div className="card grid grid-cols-2 md:grid-cols-5">
      <Tile title="Containers" link={{ to: '/apps' }} fact={workloads && containers(workloads)} />
      <Tile title="Vulnerabilities" link={{ to: '/security/cves' }} fact={security && vulnerabilities(security)} />
      <Tile title="Patches" link={{ to: '/security' }} fact={security && patches(security)} />
      <Tile title="Firewall" link={{ to: '/firewall' }} fact={firewall && wall(firewall)} />
      <Tile title="Last backup" link={{ to: '/backups' }} fact={backups && lastBackup(backups)} />
    </div>
  )
}

const looks: Partial<Record<Tone, string>> = { critical: 'text-critical', high: 'text-high' }

function Tile({ title, link, fact }: { title: string; link: LinkProps; fact?: Fact }) {
  return (
    <Link {...link} className="border-line hover:bg-raised -mt-px -ml-px flex min-h-26 flex-col gap-0.5 border-t border-l px-4 py-3">
      <span className="text-muted text-xs">{title}</span>
      <span className={`font-sans text-xl font-semibold ${(fact?.tone && looks[fact.tone]) ?? ''}`}>{fact?.value ?? '…'}</span>
      <span className="text-muted text-xs">{fact?.text}</span>
    </Link>
  )
}

function containers({ apps, platform, unmanaged }: ListWorkloadsResponse): Fact {
  const all = [...platform, ...apps].flatMap((workload) => workload.containers).concat(unmanaged)
  const bad = all.map((container) => ({ name: container.name, ...stateOf(container) })).filter((state) => state.tone === 'critical')
  const stopped = all.filter((container) => stateOf(container).tone === 'muted').length
  return {
    value: `${all.length - stopped} of ${all.length}`,
    text: bad[0] ? `${bad[0].name} is ${bad[0].text}${bad.length > 1 ? `, and ${bad.length - 1} more` : ''}` : stopped > 0 ? `${stopped} stopped` : 'All of them run',
    tone: bad.length > 0 ? 'critical' : undefined,
  }
}

function vulnerabilities({ targets, vulnerabilities, scanTime }: ListVulnerabilitiesResponse): Fact {
  if (!scanTime) return { value: 'Unknown', text: 'Nobody has looked yet' }
  const critical = sum(targets.map((target) => target.critical))
  const high = sum(targets.map((target) => target.high))
  const fixable = vulnerabilities.filter((vulnerability) => vulnerability.patchId).length
  return {
    value: String(vulnerabilities.length),
    text: `${critical > 0 ? `${critical} critical` : `${high} high`}, ${fixable} with a patch`,
    tone: critical > 0 ? 'critical' : high > 0 ? 'high' : undefined,
  }
}

function patches({ patches, scanTime }: ListVulnerabilitiesResponse): Fact {
  if (!scanTime) return { value: 'Unknown', text: 'Nobody has looked yet' }
  const node = patches.filter((patch) => patch.kind === PatchKind.PACKAGE).length
  return { value: String(patches.length), text: patches.length === 0 ? 'Everything is up to date' : `${node} for the node, ${patches.length - node} for containers` }
}

function wall({ on, refused }: GetFirewallResponse): Fact {
  if (!on) return { value: 'Off', text: 'Every open port can be reached', tone: 'high' }
  return { value: 'On', text: refused.length === 0 ? 'Nobody was refused today' : `${count(refused.length, 'visitor')} refused today` }
}

function lastBackup(backups: GetBackupsResponse): Fact {
  if (!backups.target) return { value: 'None', text: 'Choose where backups go', tone: 'high' }
  const newest = newestOf(backups.items)
  const failed = backups.items.find((item) => item.problem)
  if (failed) return { value: newest?.createTime ? when(newest.createTime) : 'None', text: `The one of ${failed.title} has failed`, tone: 'critical' }
  if (!newest?.createTime) return { value: 'None', text: 'The first one is tonight', tone: 'high' }
  return { value: when(newest.createTime), text: testedOf(backups.items) ? 'A restore was tested' : 'Not tested yet' }
}

function Changes() {
  const history = useCall(['history', 'latest'], (signal) => api.listHistory({ pageSize: 6 }, { signal }), { topics: [Topic.RUNS] })
  return (
    <Section title="What changed" actions={<ButtonLink word="Show all" label="Show the whole history" to="/history" />}>
      <Load from={history}>{({ entries }) => (entries.length === 0 ? <Empty>Nothing yet.</Empty> : <EntryList>{entries.map((entry, index) => <Entry key={index} entry={entry} dated />)}</EntryList>)}</Load>
    </Section>
  )
}

const EntryList = ({ children }: { children: ReactNode }) => <ul className="card">{children}</ul>
