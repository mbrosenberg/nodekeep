import type { ReactNode } from 'react'
import { percentOf } from '../areas/storage'
import { useOverview } from '../areas/use-overview'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { HealthProblemKind, type NodeNetwork } from '../gen/nodekeep/v1/node_pb'
import { useRunAbout } from '../runs'
import { ChangeButton } from '../ui/action'
import { FactLine, type LineFact, Noted } from '../ui/fact-line'
import { bytes, count, lasting, when } from '../ui/format'
import { Mark } from '../ui/mark'
import { Menu } from '../ui/menu'
import { EntryPage } from '../ui/parts'
import { HealthNotes } from './health-notes'
import { MovedNote } from './moved-note'
import { builtIn, type NodeFact, plainAddress, platformFact, servicesFact, shortModelOf, systemOf } from './node-facts'
import { nodeTarget } from './place-link'
import { RestartNode, RestartNote } from './restart-note'
import { RiskFact } from './risk'
import { totalOf } from './severity-names'
import { useNode } from './use-node'
import { useRelease } from './use-session'
import { useWorkloads } from './use-workloads'
import { useSecuritySummary } from './vulnerabilities'

const about = { kind: SubjectKind.NODE, name: '' }

/** What all pages about the node have in common: how it is, and what to know about it. */
export function NodeFrame({ tab, children }: { tab: string; children: ReactNode }) {
  const { data: node } = useNode()
  const name = node?.hostName ?? 'Node'
  return (
    <EntryPage
      entry="nodes"
      tab={tab}
      title={name}
      about={about}
      state={<State />}
      notices={
        <>
          <MovedNote />
          <HealthNotes />
          <RestartNote inline />
        </>
      }
      facts={<NodeFacts name={name} />}
      actions={
        <Menu label={name}>
          <ChangeButton word="Scan" subject="the node" change={{ case: 'scan', value: { targets: [nodeTarget] } }} />
          <RestartNode />
          <ChangeButton word="Shut down" subject="the node" change={{ case: 'shutDownNode', value: {} }} />
          <p className="type-small text-bone-3 px-2.5 pb-1.5">Only somebody at the node can turn it on again.</p>
        </Menu>
      }
    >
      {children}
    </EntryPage>
  )
}

/** Says for how long it has been up, and what it is. */
function State() {
  const { data: node } = useNode()
  const isLive = useRunAbout(about) !== undefined
  if (!node) return <span>…</span>
  const { bootTime, model, memoryBytes, operatingSystem } = node
  const memory = memoryBytes > 0n && bytes(builtIn(memoryBytes))
  const machine = [model ? [shortModelOf(model), memory].filter(Boolean).join(' with ') : memory && `${memory} of memory`, systemOf(operatingSystem)].filter(Boolean).join(', ')
  return (
    <span className="inline-flex min-w-0 items-baseline gap-2">
      {!isLive && <Mark kind="good" />}
      <span className="min-w-0">
        <span className={isLive ? '' : 'text-bone-1 font-medium'}>{bootTime ? `Up ${lasting(bootTime)}.` : 'Up.'}</span> {machine}.
      </span>
    </span>
  )
}

function addressFact({ now, next, interface: name }: NodeNetwork): Partial<LineFact> {
  if (!now) return { value: 'None' }
  const how = now.automatic ? 'From the router' : 'Fixed'
  return {
    value: <span className="type-mono font-normal">{plainAddress(now.address)}</span>,
    more: next ? (
      <Noted mark="waits">{next.automatic ? 'The router decides after a restart' : `${plainAddress(next.address)} after a restart`}</Noted>
    ) : (
      <>
        {how}, over <span className="type-mono-small">{name}</span>
      </>
    ),
  }
}

const lineOf = ({ value, more, mark }: NodeFact): Partial<LineFact> => ({ value, more: mark ? <Noted mark={mark}>{more}</Noted> : more })

/** The services of Nodekeep. They run in containers, and the others do not. */
function usePlatformFact(): Partial<LineFact> {
  const platform = useWorkloads().data?.platform
  const targets = useSecuritySummary().data?.targets
  const newer = useRelease().data?.newer
  if (!platform) return {}
  const fact = platformFact(platform)
  const line = lineOf(fact)
  if (fact.mark) return line
  if (newer) return { ...line, more: <Noted mark="better">Nodekeep {newer} is there</Noted> }
  const names = new Set(platform.flatMap(({ containers }) => containers.map(({ name }) => name)))
  const updates = (targets ?? []).filter(({ update, containers }) => update && containers.some((name) => names.has(name)))
  const [only] = updates
  if (!only) return line
  return { ...line, more: <Noted mark={only.update?.doubt ? 'wrong' : 'better'}>{updates.length > 1 ? `${updates.length} have newer versions` : `${only.title} has a newer version`}</Noted> }
}

/** The programs of Debian. */
function useServicesFact(): Partial<LineFact> {
  const services = useOverview().data?.services
  return services ? lineOf(servicesFact(services)) : {}
}

function useSecurityFact(): Partial<LineFact> {
  const { data } = useSecuritySummary()
  if (!data) return {}
  const target = data.targets.find(({ id }) => id === nodeTarget)
  if (!target?.scanTime) return { value: 'Not scanned' }
  const cves = totalOf(target)
  if (cves === 0) return { value: 'No CVE', more: `Scanned ${when(target.scanTime)}` }
  const { nodeClosingPatches: patches, nodeClosed } = data
  const closed = nodeClosed < cves ? nodeClosed : cves === 1 ? 'it' : `all ${cves}`
  return {
    value: <RiskFact risk={target.risk} cves={cves} />,
    more: patches > 0 ? `${count(patches, 'patch closes', 'patches close')} ${closed}` : 'No patch yet',
  }
}

/** The disk of the system. What all disks have is under Storage. */
function useDiskFact(): Partial<LineFact> {
  const { data } = useOverview()
  if (!data) return {}
  const { mounts = [], problems = [], removableBytes } = data.storage ?? {}
  const disk = mounts.find(({ path }) => path === '/')
  if (!disk) return { value: 'Unknown' }
  const isFull = problems.some(({ kind, subjects }) => kind === HealthProblemKind.DISK_FULL && subjects.includes('/'))
  return {
    value: (
      <>
        <span className={isFull ? 'text-orange' : ''}>{percentOf(disk)}</span> full
      </>
    ),
    more: isFull && removableBytes ? `Clean up frees ${bytes(removableBytes)}` : `${bytes(disk.totalBytes - disk.usedBytes)} free`,
  }
}

function NodeFacts({ name }: { name: string }) {
  const { data: node } = useNode()
  const platform = usePlatformFact()
  const services = useServicesFact()
  const security = useSecurityFact()
  const disk = useDiskFact()
  const { isError } = useOverview()
  const facts: [string, string, Partial<LineFact>][] = [
    ['Address', '/nodes/system', node?.network ? addressFact(node.network) : node ? { value: 'None' } : {}],
    ['Platform', '/nodes/platform', platform],
    ['Services', '/nodes/services', services],
    ['Security', '/nodes/security', security],
    ['Disk', '/storage', disk],
  ]
  return <FactLine label={`About ${name}`} facts={facts.map(([label, to, fact]) => ({ label, link: { to }, value: isError ? 'Unknown' : '…', ...fact }))} />
}
