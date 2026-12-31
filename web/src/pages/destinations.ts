import { type Destination, type OutgoingConnection, PortProtocol } from '../gen/nodekeep/v1/firewall_pb'

const protocols: Record<PortProtocol, string> = { [PortProtocol.UNSPECIFIED]: '', [PortProtocol.TCP]: 'TCP', [PortProtocol.UDP]: 'UDP' }

type Wanted = Pick<Destination, 'to' | 'ports' | 'protocol'>

/** Reads lines such as "api.example.com 443, 8000-8010 TCP". */
export const destinationsIn = (text: string): Wanted[] =>
  text
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean)
    .map((line) => {
      const [, to = '', ports = '', protocol = ''] = /^(\S+)\s*(.*?)\s*(tcp|udp)?$/i.exec(line) ?? []
      return { to, ports, protocol: { tcp: PortProtocol.TCP, udp: PortProtocol.UDP }[protocol.toLowerCase()] ?? PortProtocol.UNSPECIFIED }
    })

/** The line for each destination, as destinationsIn reads it. */
export const linesOf = (destinations: Wanted[]) => destinations.map(({ to, ports, protocol }) => [to, ports, protocols[protocol]].filter(Boolean).join(' ')).join('\n')

/**
 * What allows a connection again. A name also stands for the addresses that it has later.
 * There is nothing for a ping: without a port, everything there would be allowed.
 */
export const destinationsOf = ({ names, address, port, protocol }: OutgoingConnection): Wanted[] =>
  port ? (names.length > 0 ? names : [address]).map((to) => ({ to, ports: String(port), protocol })) : []

/** The lines for everything that an app has connected to. */
export const linesFrom = (connections: OutgoingConnection[]) => {
  const lines = linesOf(connections.filter(({ connections }) => connections > 0n).flatMap(destinationsOf)).split('\n')
  return [...new Set(lines)].join('\n')
}

/** How a page calls the other end of a connection. */
export const titleOf = ({ names, address }: OutgoingConnection) => names.join(', ') || address

/** How a table shows the port of a connection. */
export const portOf = ({ port, protocol }: OutgoingConnection) => [port || '', protocols[protocol]].filter(Boolean).join(' ')
