import type { GetFirewallResponse } from '../gen/nodekeep/v1/firewall_pb'
import type { Address } from '../gen/nodekeep/v1/network_pb'
import { Access } from '../gen/nodekeep/v1/route_pb'
import { Reach, type ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { type GetVpnResponse, VpnState } from '../gen/nodekeep/v1/vpn_pb'
import type { ListWorkloadsResponse, Workload } from '../gen/nodekeep/v1/workload_pb'
import { count } from '../ui/format'
import type { Tone } from '../ui/tone'
import { stateOfAll } from './container-state'
import { toneOfRisk } from './risk-look'

/** Something that others can reach, or the ones who do. */
export interface Place {
  id: string
  title: string
  text: string
  tone: Tone
  /** 0 for who comes, 1 for the way in, 2 for what it leads to, and 3 for what is behind it. */
  column: 0 | 1 | 2 | 3
  /** Name of the app, if it is one. */
  app?: string
  /** The address of a device, if it is one. */
  host?: string
}

interface Way {
  from: string
  to: string
  internet: boolean
}

export interface ExposureMap {
  places: Place[]
  ways: Way[]
  /** Apps and devices with an address that have no place on the map. */
  more: number
}

const most = 7
/** The container behind which everything with an address is. */
const front = 'traefik'

/** Says who can reach what, from the open ports and the addresses. */
export function mapOf({ on, ports }: GetFirewallResponse, { apps, platform }: ListWorkloadsResponse, targets: ScanTarget[], vpn?: GetVpnResponse, addresses: Address[] = []): ExposureMap {
  const places: Place[] = []
  const ways: Way[] = []
  // The firewall takes the devices of the VPN for those at home.
  const inside = vpn?.state === VpnState.ON ? ['home', 'vpn'] : ['home']

  // All ports of a program together are one way in.
  const doors = new Map<string, { ports: Set<number>; internet: boolean }>()
  for (const { owner, port, reach } of ports) {
    if (reach === Reach.CONTAINERS) continue
    const door = doors.get(owner) ?? { ports: new Set(), internet: false }
    door.ports.add(port)
    door.internet ||= reach === Reach.INTERNET
    doors.set(owner, door)
  }
  const open = !on || Boolean(doors.get(front)?.internet)
  const found = apps
    .filter(({ routes }) => routes.length > 0)
    .map((app) => ({ app, internet: open && app.routes.some((route) => route.internet), risk: riskOf(app, targets) }))
    .sort((a, b) => Number(b.internet) - Number(a.internet) || b.risk - a.risk || a.app.title.localeCompare(b.app.title))
  const devices = addresses
    .flatMap(({ route, title, problem, otherCertificate }) => (route?.device ? [{ title, broken: !!problem || !!otherCertificate, host: route.host, internet: open && route.internet, unasked: route.access === Access.PUBLIC }] : []))
    .sort((a, b) => Number(b.internet) - Number(a.internet) || a.title.localeCompare(b.title))
  // Without the firewall, the router alone decides who gets to the addresses.
  const web = doors.get(front)
  if (web) web.internet ||= [...found, ...devices].some(({ internet }) => internet)

  const order = [...doors].sort(([a, one], [b, other]) => Number(b === front) - Number(a === front) || Number(other.internet) - Number(one.internet) || a.localeCompare(b))
  for (const [owner, { ports, internet }] of order) {
    const id = `door ${owner}`
    const title = owner === 'sshd' ? 'SSH' : (platform.find(({ containers }) => containers.some(({ name }) => name === owner))?.title ?? owner)
    places.push({ id, title, text: `Port ${[...ports].sort((a, b) => a - b).join(', ')}`, tone: internet && owner !== front ? 'high' : 'muted', column: 1 })
    for (const from of inside) ways.push({ from, to: id, internet: false })
    if (internet) ways.push({ from: 'internet', to: id, internet: true })
  }

  for (const { app, internet, risk } of found.slice(0, most)) {
    const id = `app ${app.name}`
    const tone = app.problem ? 'critical' : (toneOfRisk(risk) ?? 'muted')
    places.push({ id, title: app.title, text: risk > 0 && !app.problem ? `Risk ${risk}` : stateOfAll(app).text, tone, column: 2, app: app.name })
    ways.push({ from: `door ${front}`, to: id, internet })
    const behind = app.containers.filter(({ name }) => app.routes.every((route) => route.container !== name))
    if (behind.length > 0) {
      const names = behind.map((container) => container.name.replace(`${app.name}-`, ''))
      const own = behind.some((container) => doors.has(container.name))
      places.push({ id: `behind ${app.name}`, title: names.join(', '), text: own ? 'Has an open port' : 'Only for this app', tone: 'muted', column: 3, app: app.name })
      ways.push({ from: id, to: `behind ${app.name}`, internet })
    }
  }

  const shown = devices.slice(0, Math.max(0, most - found.length))
  for (const { title, broken, host, internet, unasked } of shown) {
    const [text, tone]: [string, Tone] = internet && unasked ? ['No sign-in', 'critical'] : broken ? ['Does not work', 'critical'] : ['Device at home', 'muted']
    places.push({ id: `device ${host}`, title, text, tone, column: 2, host })
    ways.push({ from: `door ${front}`, to: `device ${host}`, internet })
  }

  const outside = ways.some((way) => way.internet)
  places.push({ id: 'internet', title: 'Internet', text: outside ? 'Through your router' : 'Reaches nothing', tone: 'muted', column: 0 })
  places.push({ id: 'home', title: 'Home', text: 'Your own network', tone: 'muted', column: 0 })
  if (vpn?.state === VpnState.ON) places.push({ id: 'vpn', title: 'VPN', text: count(vpn.devices.length, 'device'), tone: 'muted', column: 0 })
  return { places, ways, more: found.slice(most).length + devices.length - shown.length }
}

/** The risk already counts from where somebody can reach the app. */
const riskOf = (app: Workload, targets: ScanTarget[]) => Math.max(0, ...targets.filter((target) => target.workloads.includes(app.name)).map((target) => target.risk))
