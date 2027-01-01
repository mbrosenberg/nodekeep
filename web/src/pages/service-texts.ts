import { PortProtocol } from '../gen/nodekeep/v1/firewall_pb'
import { type NodeService, ServiceAction, type ServicePort, ServiceState, ServiceVerdict } from '../gen/nodekeep/v1/node_pb'
import { Reach } from '../gen/nodekeep/v1/security_pb'
import { bytes, count, lasting, listOf, onDay } from '../ui/format'
import type { MarkKind } from '../ui/mark'
import { type Offer, powerOfService } from './offers'

/** How long the agent keeps what it needs to install a service again. */
const keptDays = 30

const states: Record<ServiceState, { mark: MarkKind; text: string }> = {
  [ServiceState.UNSPECIFIED]: { mark: 'none', text: 'Unknown' },
  [ServiceState.RUNNING]: { mark: 'good', text: 'Runs' },
  [ServiceState.STOPPED]: { mark: 'off', text: 'Stopped' },
  [ServiceState.STARTING]: { mark: 'running', text: 'Starting' },
  [ServiceState.FAILED]: { mark: 'wrong', text: 'Failed' },
}

/** How a service is, and since when. */
export function stateOfService({ state, since }: NodeService) {
  return { ...states[state], since: since && (state === ServiceState.RUNNING ? lasting(since) : onDay(since)) }
}

export const verdicts: Record<ServiceVerdict, { title: string; mark?: MarkKind }> = {
  [ServiceVerdict.UNSPECIFIED]: { title: 'Unknown', mark: 'none' },
  [ServiceVerdict.NOT_NEEDED]: { title: 'Not needed here', mark: 'better' },
  [ServiceVerdict.UNKNOWN]: { title: 'Unknown', mark: 'none' },
  [ServiceVerdict.UNCHECKED]: { title: 'Not checked', mark: 'none' },
  [ServiceVerdict.IN_USE]: { title: 'In use' },
  [ServiceVerdict.NEEDED]: { title: 'Needed' },
}

const order = [ServiceVerdict.NOT_NEEDED, ServiceVerdict.UNCHECKED, ServiceVerdict.UNKNOWN, ServiceVerdict.UNSPECIFIED, ServiceVerdict.IN_USE, ServiceVerdict.NEEDED]

/** One that has failed comes first, and then what somebody can do without. */
export const byVerdict = (services: readonly NodeService[]) =>
  services.toSorted((a, b) => Number(b.state === ServiceState.FAILED) - Number(a.state === ServiceState.FAILED) || order.indexOf(a.verdict) - order.indexOf(b.verdict))

const numbersOf = (ports: readonly ServicePort[]) => [...new Set(ports.map(({ port }) => port))]

/** Names the ports, such as "22", "5353 UDP", or "111 TCP + UDP". TCP is the usual one. */
export const portsText = (ports: readonly ServicePort[]) =>
  numbersOf(ports)
    .map((number) => {
      const protocols = ports.filter(({ port }) => port === number).map(({ protocol }) => protocol)
      if (!protocols.includes(PortProtocol.UDP)) return `${number}`
      return protocols.length > 1 ? `${number} TCP + UDP` : `${number} UDP`
    })
    .join(', ')

const reaches: Record<Reach, { short: string; long: string }> = {
  [Reach.UNSPECIFIED]: { short: '', long: '' },
  [Reach.CONTAINERS]: { short: 'closed by the firewall', long: 'The firewall keeps it closed for all other devices.' },
  [Reach.HOME]: { short: 'open at home', long: 'Every device at home can reach it.' },
  [Reach.INTERNET]: { short: 'open to the internet', long: 'Everybody on the internet can reach it.' },
}

/** From where others reach at least one of the ports. */
export const reachOf = (ports: readonly ServicePort[]) => reaches[Math.max(Reach.UNSPECIFIED, ...ports.map(({ reach }) => reach)) as Reach]

/** Returns the version that its makers know, such as "4.22.4" for "2:4.22.4+dfsg-1". */
export const plainVersion = (version: string) => version.replace(/^\d+:/, '').replace(/-[^-]*$/, '').replace(/[+~].*$/, '')

const sentence = (text: string) => (text ? `${text.replace(/\.$/, '')}.` : '')

/** Says who needs a service, or why nobody does, and since when its package is there. */
export function whoNeeds({ verdict, reason, neededBy, package: name, packageUnknown, installedTime }: NodeService) {
  const users = listOf(neededBy)
  const who =
    verdict === ServiceVerdict.NOT_NEEDED
      ? `${/^nothing/i.test(reason) ? '' : 'Nothing. '}${sentence(reason)}`
      : verdict === ServiceVerdict.NEEDED || verdict === ServiceVerdict.IN_USE
        ? sentence(users || reason)
        : `${sentence(reason)}${users && ` It may be for ${users}.`}`
  const came = packageUnknown ? 'Nodekeep could not find out its package.' : !name ? 'It belongs to no package of Debian.' : installedTime ? `This version of the package \`${name}\` came ${onDay(installedTime)}.` : `It belongs to the package \`${name}\`.`
  return [who, came].filter(Boolean).join(' ')
}

export function whatListens({ ports, portsUnknown }: NodeService) {
  if (ports.length === 0) return portsUnknown ? 'Nodekeep could not find out its ports.' : 'No port that others could reach.'
  const isOne = numbersOf(ports).length === 1
  return `${isOne ? 'Port' : 'Ports'} \`${portsText(ports)}\`. ${reachOf(ports).long}${portsUnknown ? ' There can be more.' : ''}`
}

/** Says what is known about the vulnerabilities of its package. */
export function cvesText({ package: name, packageVersion, vulnerabilities }: NodeService) {
  const what = `\`${name} ${plainVersion(packageVersion)}\``
  if (vulnerabilities === undefined) return 'Nobody has scanned the node yet.'
  return vulnerabilities === 0 ? `None is known in ${what}.` : `${count(vulnerabilities, 'is', 'are')} known in ${what}.`
}

export const canRemove = ({ verdict, removal }: NodeService) => verdict === ServiceVerdict.NOT_NEEDED && removal !== undefined && removal.blocked === ''

export function adviceOf(service: NodeService) {
  const { name, state, verdict, ports, removal, canStop } = service
  if (canRemove(service)) return `Nothing here needs ${name}, so remove it.${ports.length > 0 ? ' One program less listens.' : ''}`
  const mayStop = canStop && state !== ServiceState.STOPPED
  if (verdict === ServiceVerdict.NOT_NEEDED) return `Nothing here needs ${name}, but Nodekeep cannot remove it. ${sentence(removal?.blocked ?? '')}${mayStop ? ' You can stop it.' : ''}`
  if (state === ServiceState.FAILED) return 'Restart it. If it fails again, its log says why.'
  if (verdict === ServiceVerdict.UNCHECKED) return 'Nodekeep could not check now who needs it, so leave it as it is. Look here again once everything on the node works.'
  if (verdict === ServiceVerdict.UNKNOWN && mayStop) return 'If you do not use it, stop it. If something is missing then, Start brings it back.'
  return 'Leave it as it is.'
}

/** Says what goes away, what stays, and how it comes back. It is only for a service that can go. */
export function whatRemoveDoes({ name, ports, removal }: NodeService) {
  const { packages = [], services = [], sizeBytes = 0n } = removal ?? {}
  const [own = name, ...others] = packages
  const along = others.length === 0 ? '' : others.length === 1 ? ` and \`${others[0]}\`` : ` and ${others.length} packages that nothing else needs`
  return [
    `Removes \`${own}\`${along}, ${bytes(sizeBytes)}.`,
    services.length > 0 && `${listOf(services)} ${services.length === 1 ? 'goes' : 'go'} with it.`,
    ports.length > 0 && `Nothing listens on ${listOf(numbersOf(ports).map((port) => `\`${port}\``))} any more.`,
    `Its settings and data stay. Nodekeep keeps the packages for ${keptDays} days, and Undo installs them again.`,
  ]
    .filter(Boolean)
    .join(' ')
}

/** Which action the row of a service has. Its open part has the others. */
export function actionOf(service: NodeService): Offer | undefined {
  const { name, state, verdict } = service
  if (canRemove(service)) return { word: 'Remove', change: { case: 'removeService', value: { name } } }
  const offers = powerOfService(service)
  const canDoWithout = verdict === ServiceVerdict.UNKNOWN || verdict === ServiceVerdict.NOT_NEEDED
  const wanted = state === ServiceState.STOPPED ? ServiceAction.START : canDoWithout && state === ServiceState.RUNNING ? ServiceAction.STOP : ServiceAction.RESTART
  return offers.find(({ change }) => change.case === 'controlService' && change.value.action === wanted)
}

/** Says how many services there are, and what they do. The last part is what somebody can look at. */
export function summaryOf(services: readonly NodeService[]): [text: string, unneeded: string] {
  const running = services.filter(({ state }) => state === ServiceState.RUNNING).length
  const listening = services.filter(({ ports }) => ports.length > 0).length
  const unneeded = services.filter(({ verdict }) => verdict === ServiceVerdict.NOT_NEEDED).length
  const ports = services.some(({ portsUnknown }) => portsUnknown) ? 'but Nodekeep could not find out which ones listen on the network' : `${count(listening, 'listens', 'listen')} on the network`
  return [`${count(services.length, 'program')} of Debian. ${count(running, 'runs', 'run')}, ${ports}`, unneeded > 0 ? `${count(unneeded, 'is', 'are')} not needed here` : '']
}
