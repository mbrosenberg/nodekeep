import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { GetFirewallResponseSchema } from '../gen/nodekeep/v1/firewall_pb'
import { Reach } from '../gen/nodekeep/v1/security_pb'
import { GetVpnResponseSchema, VpnState } from '../gen/nodekeep/v1/vpn_pb'
import { ListWorkloadsResponseSchema } from '../gen/nodekeep/v1/workload_pb'
import { mapOf } from './exposure-map'

const workloads = create(ListWorkloadsResponseSchema, {
  apps: [{ name: 'photos', title: 'Photos', routes: [{ host: 'photos.home.example.dev', container: 'photos-web' }], containers: [{ name: 'photos-web' }, { name: 'photos-db' }] }],
})
const behind = (reach: Reach) => {
  const firewall = create(GetFirewallResponseSchema, { on: true, ports: [{ owner: 'traefik', port: 443, reach: Reach.HOME }, { owner: 'photos-db', port: 5432, reach }] })
  return mapOf(firewall, workloads, []).places.find((place) => place.id === 'behind photos')?.text
}

test('says that only the app reaches a container without an open port', () => {
  expect(behind(Reach.CONTAINERS)).toBe('Only for this app')
  expect(behind(Reach.HOME)).toBe('Has an open port')
})

test('shows who comes over the VPN only while it is on', () => {
  const firewall = create(GetFirewallResponseSchema, { on: true, ports: [{ owner: 'traefik', port: 443, reach: Reach.INTERNET }, { owner: 'sshd', port: 22, reach: Reach.HOME }] })
  const map = (state: VpnState) => mapOf(firewall, workloads, [], create(GetVpnResponseSchema, { state, devices: [{ name: 'phone' }, { name: 'laptop' }] }))
  const reached = (state: VpnState, from: string) => map(state).ways.filter((way) => way.from === from && !way.internet).map((way) => way.to)
  expect(map(VpnState.ON).places.find((place) => place.id === 'vpn')?.text).toBe('2 devices')
  expect(reached(VpnState.ON, 'vpn')).toEqual(reached(VpnState.ON, 'home'))
  expect(reached(VpnState.ON, 'vpn')).toEqual(['door traefik', 'door sshd'])
  expect(map(VpnState.OFF).places.some((place) => place.id === 'vpn')).toBe(false)
  expect(reached(VpnState.OFF, 'vpn')).toEqual([])
})
