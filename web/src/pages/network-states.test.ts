import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { durationFromMs, timestampFromMs } from '@bufbuild/protobuf/wkt'
import { afterEach, expect, test, vi } from 'vitest'
import { GetFirewallResponseSchema } from '../gen/nodekeep/v1/firewall_pb'
import { type Address, AddressSchema } from '../gen/nodekeep/v1/network_pb'
import { GetVpnResponseSchema, VpnState } from '../gen/nodekeep/v1/vpn_pb'
import { ContainerHealth, ContainerState, WorkloadSchema } from '../gen/nodekeep/v1/workload_pb'
import { stateOfAddress, stateOfAddresses, stateOfFirewall, stateOfVpn } from './network-states'

afterEach(() => vi.useRealTimers())

type More = Partial<Pick<Address, 'running' | 'problem' | 'answerTime' | 'tunnelTime' | 'containerTime'>>
const address = (title: string, more: More = {}, app = title.toLowerCase()) =>
  create(AddressSchema, { title, running: true, answerTime: durationFromMs(84), ...more, route: { host: `${title.toLowerCase()}.home.example.dev`, app, container: `${title.toLowerCase()}-web` } })
const app = (name: string, state: ContainerState, more: MessageInitShape<typeof WorkloadSchema> = {}) => create(WorkloadSchema, { name, containers: [{ name: `${name}-web`, state }], ...more })
const { EXITED, PAUSED, RESTARTING, RUNNING } = ContainerState
const at = timestampFromMs(Date.UTC(2026, 1, 1, 12))

test('says by whom an app is stopped, and tells it from one that is broken', () => {
  const addresses = [address('Photos'), address('Links', { running: false, answerTime: undefined })]
  const line = (links: ReturnType<typeof app>) => stateOfAddresses(addresses, [links])
  expect(line(app('links', EXITED, { stopTime: at, stoppedBy: 'Alex Example', stoppedByUser: true }))).toEqual({ mark: 'good', text: '1 answers. Links is stopped by you, so `links.home.example.dev` is off.' })
  expect(line(app('links', EXITED, { stopTime: at, stoppedBy: 'Sam Example (user-sam)' })).text).toContain('Links is stopped by Sam Example,')
  // It has ended by itself, or is gone.
  expect(line(app('links', EXITED))).toMatchObject({ mark: 'wrong', text: '1 answers. Links does not run.', action: { word: 'Open logs' } })
  expect(line(create(WorkloadSchema, { name: 'links' }))).toMatchObject({ mark: 'wrong', text: '1 answers. Links does not run.', action: { word: 'Show' } })
  expect(line(app('links', PAUSED))).toEqual({ mark: 'good', text: '1 answers. Links is paused.' })
  expect(stateOfAddress(address('Links', { running: false }), [app('links', PAUSED)]).action).toBeUndefined()
})

test('does not trust a container that only seems to run', () => {
  const addresses = [address('Photos'), address('Links')]
  const line = (links: ReturnType<typeof app>) => stateOfAddresses(addresses, [links])
  expect(line(app('links', RUNNING))).toEqual({ mark: 'good', text: 'All 2 answer.' })
  expect(line(app('links', RESTARTING))).toMatchObject({ mark: 'wrong', text: '1 answers. Links keeps restarting.', action: { subject: 'of links-web' } })
  expect(line(create(WorkloadSchema, { name: 'links', containers: [{ name: 'links-web', state: RUNNING, health: ContainerHealth.UNHEALTHY }] }))).toMatchObject({ mark: 'wrong', text: '1 answers. Links does not pass its health check.' })
  expect(line(create(WorkloadSchema, { name: 'links', containers: [{ name: 'links-web', state: RUNNING }, { name: 'links-db', state: EXITED, failed: true }] }))).toMatchObject({ text: '1 answers. Links does not work.', action: { subject: 'of links-db' } })
  // Nobody has asked it yet.
  expect(stateOfAddresses([address('Photos'), address('Wiki', { answerTime: undefined })], []).text).toBe('1 answers. Wiki runs, but has not answered yet.')
  expect(stateOfAddresses([address('Nodekeep', { answerTime: undefined }, '')], []).text).toBe('All 1 answer.')
})

test('has something to do for whatever does not work', () => {
  const silent = (title: string) => address(title, { problem: 'No answer.' })
  expect(stateOfAddresses([silent('Photos'), silent('Wiki')], [])).toMatchObject({ mark: 'wrong', text: 'None answers. Photos and Wiki do not work.', action: { word: 'Show', link: { to: '/network/addresses' } } })
  expect(stateOfAddresses([silent('Photos'), silent('Photos')], []).text).toBe('None answers. Photos does not answer.')
  expect(stateOfAddresses([address('Photos'), address('Wiki', { containerTime: at })], [])).toMatchObject({ mark: 'look', text: expect.stringMatching(/^All 2 answer\. `wiki\.home\.example\.dev` has refused a container /), action: { word: 'Change' } })
  expect(stateOfAddresses([address('Photos', { tunnelTime: at })], []).text).toContain('has refused a tunnel')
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
  // The page says what it means to take over a Tailscale that Nodekeep has not set up.
  for (const own of [VpnState.ON, VpnState.BROKEN, VpnState.SIGNED_OUT, VpnState.OFF]) expect(state({ state: own }).action?.word).toBe('Show')
})
