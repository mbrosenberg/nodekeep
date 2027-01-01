import { type FirewallRule, FirewallSource, type OpenPort, PortProtocol, type RefusedVisitor } from '../gen/nodekeep/v1/firewall_pb'

const names: Record<PortProtocol, string> = { [PortProtocol.UNSPECIFIED]: '', [PortProtocol.TCP]: ' TCP', [PortProtocol.UDP]: ' UDP' }

/** Returns for example "80, 443 TCP", or "53" for both protocols. */
export const portsInText = (ports: string, protocol: PortProtocol) => `${ports}${names[protocol]}`

/** Ports at which the same program waits, and for which the same rules are. */
export interface OpenPorts extends Pick<OpenPort, 'owner' | 'container' | 'allowedBy'> {
  ports: number[]
  protocol: PortProtocol
}

/** Joins the ports that belong together, with the lowest first. */
export function joinPorts(all: readonly OpenPort[]): OpenPorts[] {
  const same = <T>(a: T, b: T) => JSON.stringify(a) === JSON.stringify(b)
  // A port with both protocols is one.
  const single: OpenPorts[] = []
  for (const { owner, container, allowedBy, port, protocol } of all) {
    const other = single.find((open) => open.ports[0] === port && same([open.owner, open.container, open.allowedBy], [owner, container, allowedBy]))
    if (other && other.protocol !== protocol) other.protocol = PortProtocol.UNSPECIFIED
    else if (!other) single.push({ owner, container, allowedBy, ports: [port], protocol })
  }
  const joined: OpenPorts[] = []
  for (const open of single) {
    const other = joined.find(({ owner, container, allowedBy, protocol }) => same([owner, container, allowedBy, protocol], [open.owner, open.container, open.allowedBy, open.protocol]))
    if (other) other.ports.push(...open.ports)
    else joined.push(open)
  }
  for (const open of joined) open.ports.sort((a, b) => a - b)
  return joined.sort((a, b) => (a.ports[0] ?? 0) - (b.ports[0] ?? 0) || a.owner.localeCompare(b.owner))
}

/** The name of a rule that only keeps somebody out. Nobody has to think of one. */
export const titleOfBlock = (source: FirewallSource, address: string) => `Block ${source === FirewallSource.ADDRESS ? address : source === FirewallSource.HOME ? 'devices at home' : 'everyone'}`

/** Whether a port is among those of a rule, such as "80, 9000-9010". A rule without any is for all. */
const isIn = (ports: string, port: number) =>
  ports === '' ||
  ports.split(',').some((range) => {
    const [from = 0, to = from] = range.split('-').map(Number)
    return from <= port && port <= to
  })

/** The rule that keeps an address out where it was refused, if somebody has added one. */
export const blockOf = ({ address, port, protocol }: RefusedVisitor, rules: readonly FirewallRule[]) =>
  rules.find((rule) => rule.block && rule.address === address && isIn(rule.ports, port) && [PortProtocol.UNSPECIFIED, protocol].includes(rule.protocol))
