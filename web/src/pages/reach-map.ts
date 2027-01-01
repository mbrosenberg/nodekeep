import type { LinkProps } from '@tanstack/react-router'
import type { GetFirewallResponse } from '../gen/nodekeep/v1/firewall_pb'
import type { Address, GetNetworkResponse } from '../gen/nodekeep/v1/network_pb'
import type { Group } from '../gen/nodekeep/v1/people_pb'
import { Access } from '../gen/nodekeep/v1/route_pb'
import { Reach, type ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { type GetVpnResponse, VpnState } from '../gen/nodekeep/v1/vpn_pb'
import type { ListWorkloadsResponse, Workload } from '../gen/nodekeep/v1/workload_pb'
import { count, listOf } from '../ui/format'
import type { MarkKind } from '../ui/mark'
import { stateOfAddress } from './network-states'
import { isAdded, openTo } from './routes'
import { markOfRisk } from './risk-look'

/** Somebody who comes, a way in, or what somebody gets to. */
export interface Stop {
  key: string
  title: string
  /** What a machine wrote is between backticks. */
  text: string
  link?: LinkProps
  /** Who can open it, if it has an address. */
  who?: string
  /** The risk of an app, from 0 to 100. */
  risk?: number
  mark?: MarkKind
  /** Whether the internet gets there too. Everything else is open at home only. */
  internet?: boolean
}

/** A program that waits at a port of the node, and what is behind it. */
export interface Door extends Stop {
  to: 'node' | Stop
}

export interface ReachMap {
  internet: Stop
  home: Stop
  /** Absent while the VPN is off. Its devices get to the same as those at home. */
  vpn?: Stop
  /** What is in front of all addresses. open tells whether anybody gets to it. */
  gate: Stop & { open: boolean }
  /** What the addresses lead to. Those that the internet reaches come first. */
  targets: Stop[]
  /** Other ways into the node. */
  doors: Door[]
  node: Stop
  /** How many addresses are open to the internet, and how many ports at home. */
  addresses: number
  ports: number
  /** The app with the highest risk, if there is any. */
  worst?: Stop
}

/** The container in front of everything that has an address. */
const front = 'traefik'

interface Sources {
  firewall: GetFirewallResponse
  network: GetNetworkResponse
  workloads: ListWorkloadsResponse
  targets: ScanTarget[]
  groups?: Group[]
  vpn?: GetVpnResponse
  /** What the node is called. */
  node: string
  /** How many apps and devices are shown on their own. Other stops name the rest. */
  most: number
}

/** Says who can reach what, from the open ports and the addresses. */
export function mapOf({ firewall: { on, ports }, network, workloads, targets: scanned, groups, vpn, node, most }: Sources): ReachMap {
  // All ports of a program together are one way in.
  const ways = new Map<string, { ports: Set<number>; internet: boolean; container: boolean }>()
  for (const { owner, port, reach, container } of ports) {
    if (reach === Reach.CONTAINERS) continue
    const way = ways.get(owner) ?? { ports: new Set(), internet: false, container }
    way.ports.add(port)
    way.internet ||= reach === Reach.INTERNET
    ways.set(owner, way)
  }
  const web = ways.get(front)
  // Without the firewall, the router alone decides who gets to the addresses.
  const isOpen = web !== undefined && (!on || web.internet)
  const all = [...workloads.apps, ...workloads.platform]
  const own = network.addresses.filter(({ route }) => !isAdded(route)).map((address) => stopOf([address], all, isOpen, 0, groups))
  const nameOf = ({ route }: Address) => route?.app || route?.host
  const withApps = network.addresses.filter(({ route }) => isAdded(route))
  const added = [...new Set(withApps.map(nameOf))]
    .map((name) => stopOf(withApps.filter((address) => nameOf(address) === name), all, isOpen, riskOf(name, scanned), groups))
    .sort((a, b) => Number(b.internet) - Number(a.internet) || Number(b.mark === 'wrong') - Number(a.mark === 'wrong') || (b.risk ?? 0) - (a.risk ?? 0) || a.title.localeCompare(b.title))
  const worst = added.reduce<Stop | undefined>((worst, stop) => ((stop.risk ?? 0) > (worst?.risk ?? 0) ? stop : worst), undefined)
  // The app with the highest risk always has its place, and then what does not work.
  const urgency = (stop: Stop) => (stop === worst ? 2 : Number(stop.mark === 'wrong'))
  const first = new Set(added.length <= most + 1 ? added : added.toSorted((a, b) => urgency(b) - urgency(a)).slice(0, most))
  const shown = added.filter((stop) => first.has(stop))
  // The internet must not seem to reach what is for home.
  const more = [true, false].flatMap((internet) => restOf(added.filter((stop) => !first.has(stop) && stop.internet === internet), internet))
  // Everything that the internet reaches stands next to each other.
  const targets = [...shown, ...own, ...more].sort((a, b) => Number(b.internet) - Number(a.internet))

  const doors = [...ways]
    .filter(([owner]) => owner !== front)
    .map(([owner, { ports, internet, container }]): Door => {
      const isIn = ({ containers }: Workload) => containers.some(({ name }) => name === owner)
      const app = workloads.apps.find(isIn)
      const service = workloads.platform.find(isIn)
      const past = { key: `past ${owner}`, text: 'Without the sign-in of Nodekeep' }
      return {
        key: `door ${owner}`,
        title: names[owner] ?? service?.title ?? (owner || 'A program'),
        text: `\`${numbersOf(ports)}\``,
        link: { to: '/network/firewall' },
        internet,
        mark: internet ? 'look' : undefined,
        to: app
          ? { ...past, title: app.title, link: { to: '/apps/$name', params: { name: app.name } } }
          : container && !service
            ? { ...past, title: owner, link: { to: '/containers/$name', params: { name: owner } } }
            : 'node',
      }
    })
    // What leads to the node stands next to each other.
    .sort((a, b) => Number(a.to !== 'node') - Number(b.to !== 'node') || Number(b.internet) - Number(a.internet) || a.title.localeCompare(b.title))
  const reached = targets.some(({ internet }) => internet) || doors.some(({ internet }) => internet) || (on && web?.internet)
  return {
    internet: { key: 'internet', title: 'Internet', text: reached ? 'Anyone' : 'Reaches nothing' },
    home: { key: 'home', title: 'Home', text: homeOf(network) },
    vpn: vpn?.state === VpnState.ON ? { key: 'vpn', title: 'VPN', text: `${vpn.devices.length} of your devices`, link: { to: '/network/vpn' } } : undefined,
    gate: { key: 'gate', title: 'Traefik', text: web ? `\`${numbersOf(web.ports)}\`` : 'Waits at no port', link: { to: '/network/firewall' }, open: web !== undefined, internet: reached && web !== undefined && (web.internet || targets.some(({ internet }) => internet)) },
    targets: web ? targets : [],
    doors,
    node: { key: 'node', title: node, text: 'The node itself', link: { to: '/nodes' } },
    addresses: network.addresses.filter(({ route }) => isOpen && route?.internet).length,
    ports: [...ways.values()].reduce((sum, { ports }) => sum + ports.size, 0),
    worst,
  }
}

/** One stop for several that have no place of their own. A single one can just as well have it. */
function restOf(rest: Stop[], internet: boolean): Stop[] {
  if (rest.length < 2) return rest
  return [
    {
      key: `more ${internet ? 'internet' : 'home'}`,
      title: count(rest.length, 'more', 'more'),
      text: rest.map(({ title }) => title).join(', '),
      link: { to: '/network/addresses', search: { from: internet ? 'internet' : 'home' } },
      mark: rest.find(({ mark }) => mark === 'wrong')?.mark,
      internet,
    },
  ]
}

/** What is better known by what it is for. */
const names: Record<string, string> = { coredns: 'Names', sshd: 'SSH' }

const numbersOf = (ports: Set<number>) => [...ports].sort((a, b) => a - b).join(', ')

const homeOf = ({ homeNetwork, homeDevices }: GetNetworkResponse) => (homeNetwork && homeDevices > 0 ? `${count(homeDevices, 'device')} in \`${homeNetwork}\`` : homeNetwork ? `\`${homeNetwork}\`` : 'Your own network')

/** The risk already counts from where somebody can reach the app. */
const riskOf = (app: string | undefined, targets: ScanTarget[]) => Math.max(0, ...targets.filter(({ workloads }) => app !== undefined && workloads.includes(app)).map(({ risk }) => risk))

/** An app or a device with all of its addresses. */
function stopOf(addresses: Address[], workloads: Workload[], isOpen: boolean, risk: number, groups?: Group[]): Stop {
  const [{ title, route }] = addresses as [Address]
  const routes = addresses.flatMap(({ route }) => route ?? [])
  const internet = isOpen && routes.some(({ internet }) => internet)
  const isUnasked = route?.device && routes.some(({ internet, access }) => isOpen && internet && access === Access.PUBLIC)
  const states = addresses.map((address) => stateOfAddress(address, workloads))
  const problem = states.find(({ mark }) => mark === 'wrong') ?? (states.some(({ mark }) => mark === 'good') ? undefined : states[0])
  const who = openTo(routes, groups)
  return {
    key: `to ${route?.host}`,
    title,
    text: isUnasked ? 'Everyone, without a sign-in' : problem ? problem.text.replace(/^./, (letter) => letter.toUpperCase()) : who,
    who,
    link: route?.app ? { to: '/apps/$name', params: { name: route.app } } : isAdded(route) ? { to: '/network/address', search: { host: route?.host } } : { to: '/network/domain' },
    risk: risk || undefined,
    mark: isUnasked || problem?.mark === 'wrong' ? 'wrong' : markOfRisk(risk),
    internet,
  }
}

/** Says everything that the picture shows. */
export function describe({ internet, home, vpn, gate, targets, doors, node, worst }: ReachMap): string {
  const from = (stops: Stop[]) => listOf(stops.map(({ title }) => title))
  const outside = [...targets, ...doors].filter((stop) => stop.internet)
  return [
    outside.length > 0 ? `From the internet: ${from(outside)}.` : `The internet ${internet.text === 'Anyone' ? `gets to ${gate.title} only` : 'reaches nothing'}.`,
    `From ${home.title.toLowerCase()}${vpn ? ', and from the VPN in the same way' : ''}:`,
    targets.length > 0 ? `${from(targets)} through ${gate.title} at port ${gate.text}.` : '',
    ...doors.map(({ title, text, to }) => `${to === 'node' ? node.title : to.title} through ${title} at port ${text}.`),
    worst?.risk ? `${worst.title} has the highest risk, ${worst.risk}.` : '',
  ]
    .filter(Boolean)
    .join(' ')
    .replaceAll('`', '')
}
