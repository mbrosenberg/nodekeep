import { type GetFirewallResponse, FirewallSource } from '../gen/nodekeep/v1/firewall_pb'
import type { GetNetworkResponse } from '../gen/nodekeep/v1/network_pb'
import type { ScanTarget } from '../gen/nodekeep/v1/security_pb'
import type { ListWorkloadsResponse, Workload } from '../gen/nodekeep/v1/workload_pb'
import { sum } from '../ui/format'
import type { Tone } from '../ui/parts'
import { stateOfAll } from './container-state'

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
}

export interface Way {
  from: string
  to: string
  internet: boolean
}

export interface ExposureMap {
  places: Place[]
  ways: Way[]
  /** Apps with an address that have no place on the map. */
  more: number
}

const mostApps = 7
const web = 'traefik'

/** Says who can reach what, from the rules of the firewall and the addresses. */
export function mapOf(firewall: GetFirewallResponse, network: GetNetworkResponse, { apps }: ListWorkloadsResponse, targets: ScanTarget[]): ExposureMap {
  const places: Place[] = []
  const ways: Way[] = []
  const sources = new Map(firewall.rules.map((rule) => [rule.title, rule.source]))

  // All ports of a program together are one way in.
  const doors = new Map<string, { ports: Set<number>; internet: boolean }>()
  for (const { owner, port, allowedBy } of firewall.ports) {
    if (firewall.on && allowedBy.length === 0) continue
    const door = doors.get(owner) ?? { ports: new Set(), internet: false }
    door.ports.add(port)
    door.internet ||= !firewall.on || allowedBy.some((title) => sources.get(title) === FirewallSource.EVERYONE)
    doors.set(owner, door)
  }
  const order = [...doors].sort(([a, one], [b, other]) => Number(b === web) - Number(a === web) || Number(other.internet) - Number(one.internet) || a.localeCompare(b))
  for (const [owner, { ports, internet }] of order) {
    const id = `door ${owner}`
    places.push({ id, title: titleOf(owner), text: `Port ${[...ports].sort((a, b) => a - b).join(', ')}`, tone: internet && owner !== web ? 'high' : 'muted', column: 1 })
    ways.push({ from: 'home', to: id, internet: false })
    if (internet) ways.push({ from: 'internet', to: id, internet: true })
  }

  const open = doors.get(web)?.internet ?? false
  const found = apps
    .map((app) => ({ app, routes: network.addresses.filter((address) => address.route?.app === app.name).map((address) => address.route) }))
    .filter(({ routes }) => routes.length > 0)
    .map(({ app, routes }) => ({ app, inFront: routes.map((route) => route?.container), internet: open && routes.some((route) => route?.internet), ...riskOf(app, targets) }))
    .sort((a, b) => Number(b.internet) - Number(a.internet) || b.critical - a.critical || b.high - a.high || a.app.title.localeCompare(b.app.title))
  for (const { app, inFront, internet, critical, high } of found.slice(0, mostApps)) {
    const id = `app ${app.name}`
    const state = stateOfAll(app.containers)
    const risk = critical > 0 ? `${critical} critical` : high > 0 ? `${high} high` : ''
    const tone = state.tone === 'critical' || (critical > 0 && internet) ? 'critical' : critical > 0 || (high > 0 && internet) ? 'high' : 'muted'
    places.push({ id, title: app.title, text: state.tone === 'critical' ? state.text : risk || state.text, tone, column: 2, app: app.name })
    ways.push({ from: `door ${web}`, to: id, internet })
    const behind = app.containers.filter((container) => !inFront.includes(container.name))
    if (behind.length > 0) {
      const names = behind.map((container) => container.name.replace(`${app.name}-`, ''))
      places.push({ id: `behind ${app.name}`, title: names.join(', '), text: 'Only this app reaches it', tone: 'muted', column: 3, app: app.name })
      ways.push({ from: id, to: `behind ${app.name}`, internet })
    }
  }

  const outside = ways.some((way) => way.internet)
  places.push({ id: 'internet', title: 'Internet', text: outside ? 'Through your router' : 'Reaches nothing', tone: 'muted', column: 0 })
  places.push({ id: 'home', title: 'Home', text: 'Your own network', tone: 'muted', column: 0 })
  return { places, ways, more: Math.max(0, found.length - mostApps) }
}

function riskOf(app: Workload, targets: ScanTarget[]) {
  const own = targets.filter((target) => target.workloads.includes(app.name))
  return { critical: sum(own.map((target) => target.critical)), high: sum(own.map((target) => target.high)) }
}

const titles: Record<string, string> = { traefik: 'Traefik', coredns: 'CoreDNS', sshd: 'SSH' }
const titleOf = (owner: string) => titles[owner] ?? owner
