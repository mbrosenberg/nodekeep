import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { FirewallRuleSchema, FirewallSource, OpenPortSchema, PortProtocol, RefusedVisitorSchema } from '../gen/nodekeep/v1/firewall_pb'
import { blockOf, joinPorts, portsInText, titleOfBlock } from './firewall-rows'

const { TCP, UDP } = PortProtocol
const open = (owner: string, port: number, protocol: PortProtocol, ...allowedBy: string[]) => create(OpenPortSchema, { owner, port, protocol, allowedBy })
const shown = (...ports: ReturnType<typeof open>[]) => joinPorts(ports).map(({ owner, ports, protocol }) => `${owner} ${portsInText(ports.join(', '), protocol)}`)

test('joins the ports of a program with the same rule and protocol', () => {
  expect(shown(open('traefik', 443, TCP, 'Web'), open('traefik', 80, TCP, 'Web'), open('coredns', 53, UDP, 'Names'), open('coredns', 53, TCP, 'Names'))).toEqual(['coredns 53', 'traefik 80, 443 TCP'])
})

test('keeps ports apart that are not the same for a visitor', () => {
  expect(shown(open('smbd', 139, TCP), open('smbd', 445, TCP, 'Files'))).toEqual(['smbd 139 TCP', 'smbd 445 TCP'])
  expect(shown(open('media', 8096, TCP), open('media', 1900, UDP))).toEqual(['media 1900 UDP', 'media 8096 TCP'])
})

test('names a rule after whom it keeps out', () => {
  expect(titleOfBlock(FirewallSource.ADDRESS, '203.0.113.7')).toBe('Block 203.0.113.7')
  expect(titleOfBlock(FirewallSource.HOME, '')).toBe('Block devices at home')
  expect(titleOfBlock(FirewallSource.EVERYONE, '')).toBe('Block everyone')
})

test('finds the rule that keeps an address out at a port', () => {
  const visitor = create(RefusedVisitorSchema, { address: '203.0.113.7', port: 23, protocol: TCP })
  const isBlocked = (rule: object) => blockOf(visitor, [create(FirewallRuleSchema, { block: true, address: '203.0.113.7', ...rule })]) !== undefined
  expect([{}, { ports: '80, 20-25' }, { ports: '23', protocol: TCP }].map(isBlocked)).toEqual([true, true, true])
  expect([{ block: false }, { address: '203.0.113.8' }, { ports: '80, 443' }, { protocol: UDP }].map(isBlocked)).toEqual([false, false, false, false])
})
