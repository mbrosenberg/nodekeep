import type { GetFirewallResponse } from '../gen/nodekeep/v1/firewall_pb'
import { Reach, type ScanTarget } from '../gen/nodekeep/v1/security_pb'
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
/** The container behind which all apps with an address are. */
const front = 'traefik'

/** Says who can reach what, from the open ports and the addresses. */
export function mapOf({ on, ports }: GetFirewallResponse, { apps, platform }: ListWorkloadsResponse, targets: ScanTarget[]): ExposureMap {
  const places: Place[] = []
  const ways: Way[] = []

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
    .map((app) => ({ app, internet: open && app.routes.some((route) => route.internet), ...riskOf(app, targets) }))
    .sort((a, b) => Number(b.internet) - Number(a.internet) || b.critical - a.critical || b.high - a.high || a.app.title.localeCompare(b.app.title))
  // Without the firewall, the router alone decides who gets to the addresses.
  const web = doors.get(front)
  if (web) web.internet ||= found.some((app) => app.internet)

  const order = [...doors].sort(([a, one], [b, other]) => Number(b === front) - Number(a === front) || Number(other.internet) - Number(one.internet) || a.localeCompare(b))
  for (const [owner, { ports, internet }] of order) {
    const id = `door ${owner}`
    const title = owner === 'sshd' ? 'SSH' : (platform.find(({ containers }) => containers.some(({ name }) => name === owner))?.title ?? owner)
    places.push({ id, title, text: `Port ${[...ports].sort((a, b) => a - b).join(', ')}`, tone: internet && owner !== front ? 'high' : 'muted', column: 1 })
    ways.push({ from: 'home', to: id, internet: false })
    if (internet) ways.push({ from: 'internet', to: id, internet: true })
  }

  for (const { app, internet, critical, high } of found.slice(0, mostApps)) {
    const id = `app ${app.name}`
    const risk = critical > 0 ? `${critical} critical` : high > 0 ? `${high} high` : ''
    const tone = app.problem || (critical > 0 && internet) ? 'critical' : critical > 0 || (high > 0 && internet) ? 'high' : 'muted'
    places.push({ id, title: app.title, text: app.problem ? 'does not work' : risk || stateOfAll(app.containers).text, tone, column: 2, app: app.name })
    ways.push({ from: `door ${front}`, to: id, internet })
    const behind = app.containers.filter(({ name }) => app.routes.every((route) => route.container !== name))
    if (behind.length > 0) {
      const names = behind.map((container) => container.name.replace(`${app.name}-`, ''))
      const own = behind.some((container) => doors.has(container.name))
      places.push({ id: `behind ${app.name}`, title: names.join(', '), text: own ? 'Has an open port of its own' : 'Only this app reaches it', tone: 'muted', column: 3, app: app.name })
      ways.push({ from: id, to: `behind ${app.name}`, internet })
    }
  }

  const outside = ways.some((way) => way.internet)
  places.push({ id: 'internet', title: 'Internet', text: outside ? 'Through your router' : 'Reaches nothing', tone: 'muted', column: 0 })
  places.push({ id: 'home', title: 'Home', text: 'Your own network', tone: 'muted', column: 0 })
  return { places, ways, more: found.slice(mostApps).length }
}

function riskOf(app: Workload, targets: ScanTarget[]) {
  const own = targets.filter((target) => target.workloads.includes(app.name))
  return { critical: sum(own.map((target) => target.critical)), high: sum(own.map((target) => target.high)) }
}
