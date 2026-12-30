import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { OutgoingConnectionSchema, PortProtocol } from '../gen/nodekeep/v1/firewall_pb'
import { destinationsIn, destinationsOf, linesFrom, linesOf } from './destinations'

test('reads destinations with and without ports and protocol', () => {
  expect(destinationsIn(' api.example.com 443 TCP\n\n*.example.net\n192.168.1.0/24  80, 8000-8010\n2001:db8::1 udp ')).toEqual([
    { to: 'api.example.com', ports: '443', protocol: PortProtocol.TCP },
    { to: '*.example.net', ports: '', protocol: PortProtocol.UNSPECIFIED },
    { to: '192.168.1.0/24', ports: '80, 8000-8010', protocol: PortProtocol.UNSPECIFIED },
    { to: '2001:db8::1', ports: '', protocol: PortProtocol.UDP },
  ])
})

test('does not take the end of a name for a protocol', () => {
  expect(destinationsIn('mytcp\ntcp')).toEqual([
    { to: 'mytcp', ports: '', protocol: PortProtocol.UNSPECIFIED },
    { to: 'tcp', ports: '', protocol: PortProtocol.UNSPECIFIED },
  ])
})

test('writes what it reads', () => {
  const text = 'api.example.com 443 TCP\n192.168.1.0/24 80, 8000-8010\n*.example.net UDP'
  expect(linesOf(destinationsIn(text))).toBe(text)
})

const connection = (values: MessageInitShape<typeof OutgoingConnectionSchema>) =>
  create(OutgoingConnectionSchema, { address: '203.0.113.80', port: 443, protocol: PortProtocol.TCP, connections: 1n, ...values })

test('allows a connection by all names that its address can have', () => {
  expect(linesOf(destinationsOf(connection({ names: ['api.example.com', 'maps.example.com'] })))).toBe('api.example.com 443 TCP\nmaps.example.com 443 TCP')
  expect(destinationsOf(connection({}))).toEqual([{ to: '203.0.113.80', ports: '443', protocol: PortProtocol.TCP }])
})

test('does not open all ports because of a ping', () => {
  expect(destinationsOf(connection({ port: 0, protocol: PortProtocol.UNSPECIFIED }))).toEqual([])
})

test('begins a limit with what the app has connected to', () => {
  const refused = connection({ address: '203.0.113.66', connections: 0n, refused: 2n })
  const shared = connection({ names: ['api.example.com', 'maps.example.com'], address: '203.0.113.81' })
  expect(linesFrom([connection({ names: ['maps.example.com'] }), refused, connection({ port: 0 }), shared])).toBe('maps.example.com 443 TCP\napi.example.com 443 TCP')
})
