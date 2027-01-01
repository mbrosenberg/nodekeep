import { create } from '@bufbuild/protobuf'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { afterEach, expect, test, vi } from 'vitest'
import { GetFirewallResponseSchema } from '../gen/nodekeep/v1/firewall_pb'
import { AddressSchema } from '../gen/nodekeep/v1/network_pb'
import { GetVpnResponseSchema, VpnState } from '../gen/nodekeep/v1/vpn_pb'
import { WorkloadSchema } from '../gen/nodekeep/v1/workload_pb'
import { stateOfAddresses, stateOfFirewall, stateOfVpn } from './network-states'

afterEach(() => vi.useRealTimers())

const address = (title: string, more: { running?: boolean; problem?: string; container?: string } = {}) =>
  create(AddressSchema, { title, running: more.running ?? true, problem: more.problem, route: { host: `${title.toLowerCase()}.home.example.dev`, app: title.toLowerCase(), container: `${title.toLowerCase()}-web` } })
const app = (name: string, failed: boolean) => create(WorkloadSchema, { name, containers: [{ name: `${name}-web`, failed }] })

test('tells an app that is stopped from one that is broken', () => {
  const addresses = [address('Photos'), address('Links', { running: false })]
  expect(stateOfAddresses(addresses, [app('links', false)])).toEqual({ mark: 'good', text: '1 answers. Links is stopped by you, so `links.home.example.dev` is off.' })
  expect(stateOfAddresses(addresses, [app('links', true)])).toMatchObject({ mark: 'wrong', text: '1 answers. Links does not run.', action: { word: 'Open logs' } })
  expect(stateOfAddresses([address('Photos'), address('Wiki')], [])).toEqual({ mark: 'good', text: 'All 2 answer.' })
  expect(stateOfAddresses([address('Photos', { problem: 'No answer.' }), address('Wiki', { problem: 'No answer.' })], [])).toMatchObject({ mark: 'wrong', text: 'None answers. Photos and Wiki do not work.', action: undefined })
})

test('offers to turn the firewall on', () => {
  expect(stateOfFirewall(create(GetFirewallResponseSchema, { on: false })).action?.word).toBe('Turn on')
  expect(stateOfFirewall(create(GetFirewallResponseSchema, { on: true, rules: [{}, {}], blockedToday: 37n, attackers: [{ address: '203.0.113.50' }] }))).toEqual({ mark: 'good', text: 'On, with 2 rules. Blocked 37 connections today, and 1 address for a day.' })
})

test('has one thing to do for each state of the VPN', () => {
  vi.useFakeTimers({ now: Date.UTC(2026, 1, 1, 12) })
  const on = { state: VpnState.ON, managed: true, routeAllowed: true, devices: [{ name: 'phone' }], signInEndTime: timestampFromMs(Date.UTC(2026, 2, 14, 12)) }
  const state = (vpn: Parameters<typeof create<typeof GetVpnResponseSchema>>[1]) => stateOfVpn(create(GetVpnResponseSchema, vpn))
  expect(state(on)).toEqual({ mark: 'good', text: 'On. 1 of your devices, and the sign-in ends on 14 March.' })
  expect(state({ ...on, signInEndsSoon: true })).toMatchObject({ mark: 'look', action: { word: 'Renew' } })
  expect(state({ ...on, routeAllowed: false })).toMatchObject({ mark: 'look', action: { word: 'Show' } })
  expect(state({ state: VpnState.MISSING })).toMatchObject({ mark: 'off', action: { word: 'Turn on' } })
  expect(state({ state: VpnState.BROKEN, managed: true })).toMatchObject({ mark: 'wrong', action: { word: 'Turn on' } })
})
