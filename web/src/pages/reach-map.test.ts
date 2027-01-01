import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { GetFirewallResponseSchema, type OpenPortSchema } from '../gen/nodekeep/v1/firewall_pb'
import { type AddressSchema, GetNetworkResponseSchema } from '../gen/nodekeep/v1/network_pb'
import { Access } from '../gen/nodekeep/v1/route_pb'
import { Reach, ScanTargetSchema } from '../gen/nodekeep/v1/security_pb'
import { GetVpnResponseSchema, VpnState } from '../gen/nodekeep/v1/vpn_pb'
import { ListWorkloadsResponseSchema } from '../gen/nodekeep/v1/workload_pb'
import { layoutOf } from './reach-layout'
import { describe as say, mapOf, type Stop } from './reach-map'

type Port = MessageInitShape<typeof OpenPortSchema>
type Served = MessageInitShape<typeof AddressSchema>

const workloads = create(ListWorkloadsResponseSchema, {
  apps: [{ name: 'photos', title: 'Photos', containers: [{ name: 'photos-web' }, { name: 'photos-db' }] }],
  platform: [{ name: 'traefik', title: 'Traefik', containers: [{ name: 'traefik' }] }, { name: 'coredns', title: 'CoreDNS', containers: [{ name: 'coredns' }] }],
})
const web: Port = { owner: 'traefik', port: 443, reach: Reach.INTERNET, container: true }
const ssh: Port = { owner: 'sshd', port: 22, reach: Reach.HOME }

interface Example {
  on?: boolean
  ports?: Port[]
  addresses?: Served[]
  vpn?: VpnState
  risks?: Record<string, number>
  most?: number
}

const example = ({ on = true, ports = [web, ssh], addresses = [], vpn, risks = {}, most = 4 }: Example) =>
  mapOf({
    firewall: create(GetFirewallResponseSchema, { on, ports }),
    network: create(GetNetworkResponseSchema, { addresses, homeNetwork: '192.168.1.0/24', homeDevices: 14 }),
    workloads,
    targets: Object.entries(risks).map(([name, risk]) => create(ScanTargetSchema, { workloads: [name], risk })),
    vpn: vpn === undefined ? undefined : create(GetVpnResponseSchema, { state: vpn, devices: [{ name: 'phone' }, { name: 'laptop' }] }),
    node: 'pi5',
    most,
  })

const served = (app: string, internet = false): Served => ({ title: app, running: true, route: { host: `${app}.home.example.dev`, app, container: `${app}-web`, access: Access.EVERYONE, internet } })
const device = (name: string, access: Access, internet: boolean, problem = ''): Served => ({ title: name, running: true, problem, route: { host: `${name}.home.example.dev`, access, groups: ['family'], internet, device: { address: '192.168.1.30' } } })
const own: Served = { title: 'Nodekeep', running: true, route: { host: 'home.example.dev', container: 'nodekeep-server', access: Access.EVERYONE } }

test('shows a container that somebody reaches without the gate', () => {
  const past = (reach: Reach) => example({ ports: [web, { owner: 'photos-db', port: 5432, reach, container: true }] }).doors
  expect(past(Reach.CONTAINERS)).toEqual([])
  expect(past(Reach.HOME)).toMatchObject([{ title: 'photos-db', internet: false, to: { title: 'Photos' } }])
  expect(past(Reach.INTERNET)).toMatchObject([{ mark: 'look', internet: true }])
})

test('joins the ports of a program, and knows what leads to the node itself', () => {
  const { doors, ports } = example({ ports: [web, { owner: 'coredns', port: 53, reach: Reach.HOME, container: true }, { owner: 'smbd', port: 445, reach: Reach.HOME }, { owner: 'smbd', port: 139, reach: Reach.HOME }] })
  expect(doors.map(({ title, text, to }) => [title, text, to])).toEqual([['Names', '`53`', 'node'], ['smbd', '`139, 445`', 'node']])
  expect(ports).toBe(4)
})

test('shows who comes over the VPN only while it is on', () => {
  expect(example({ vpn: VpnState.ON }).vpn?.text).toBe('2 of your devices')
  expect(example({ vpn: VpnState.OFF }).vpn).toBeUndefined()
})

test('marks a device that nobody signs in to, and one that does not answer', () => {
  const addresses = [device('camera', Access.PUBLIC, true), device('nas', Access.GROUPS, false), device('printer', Access.PUBLIC, false, 'It is off.')]
  expect(example({ addresses }).targets.map(({ title, text, mark, internet }) => [title, text, mark, internet])).toEqual([
    ['camera', 'Everyone, without a sign-in', 'wrong', true],
    ['printer', 'Does not answer', 'wrong', false],
    ['nas', 'family', undefined, false],
  ])
})

test('names what has no place in the picture', () => {
  const { targets } = example({ addresses: [own, ...['a', 'b', 'c', 'd', 'e', 'f'].map((app) => served(app))], risks: { e: 78 } })
  expect(targets.map(({ title }) => title)).toEqual(['e', 'a', 'b', 'c', 'Nodekeep', '2 more'])
  expect(targets.at(-1)).toMatchObject({ text: 'd, f', link: { to: '/network/addresses' } })
  expect(example({ addresses: ['a', 'b', 'c', 'd', 'e'].map((app) => served(app)) }).targets).toHaveLength(5)
})

test('always shows the app with the highest risk, and what does not work', () => {
  const open = ['a', 'b', 'c', 'd'].map((app) => served(app, true))
  const { targets, worst } = example({ addresses: [...open, served('photos'), { ...served('wiki'), problem: 'No answer.' }, served('notes')], risks: { photos: 78 } })
  expect(targets.map(({ title }) => title)).toEqual(['a', 'b', '2 more', 'photos', 'wiki', 'notes'])
  expect(targets).toContain(worst)
})

test('keeps apart what only home reaches', () => {
  const addresses = [...['a', 'b', 'c', 'd', 'e', 'f'].map((app) => served(app, true)), served('budget'), served('wiki')]
  const { targets } = example({ addresses })
  expect(targets.slice(-2)).toMatchObject([{ title: '2 more', text: 'e, f', internet: true }, { title: '2 more', text: 'budget, wiki', internet: false }])
  // A phone has space for all of them.
  expect(example({ addresses, most: Infinity }).targets).toHaveLength(8)
})

test('knows what the internet reaches', () => {
  const closed = [{ ...web, reach: Reach.HOME }]
  const addresses = [served('photos', true), served('wiki')]
  expect(example({ addresses })).toMatchObject({ addresses: 1, internet: { text: 'Anyone' } })
  expect(example({ addresses, ports: closed })).toMatchObject({ addresses: 0, internet: { text: 'Reaches nothing' } })
  // Without the firewall, the router alone decides.
  expect(example({ addresses, ports: closed, on: false })).toMatchObject({ addresses: 1, internet: { text: 'Anyone' } })
})

test('says everything in words', () => {
  const map = example({ addresses: [served('photos', true), served('wiki')], risks: { wiki: 60 }, vpn: VpnState.ON })
  expect(say(map)).toBe('From the internet: photos. From home, and from the VPN in the same way: photos and wiki through Traefik at port 443. pi5 through SSH at port 22. wiki has the highest risk, 60.')
})

test('gives each stop a place of its own', () => {
  const addresses = [own, ...['a', 'b', 'c', 'd', 'e', 'f'].map((app, index) => served(app, index < 2))]
  const ports = [web, ssh, { owner: 'photos-db', port: 5432, reach: Reach.INTERNET, container: true }, { owner: 'smbd', port: 445, reach: Reach.HOME }]
  const many = example({ addresses, ports, vpn: VpnState.ON, risks: { c: 90 } })
  for (const [map, width] of [[many, 1056], [many, 640], [many, 560], [example({ vpn: VpnState.ON }), 1056], [example({ ports: [] }), 640]] as const) {
    const { stops, height, stopWidth, stopHeight } = layoutOf(map, width, map.worst)
    const places = stops.map(({ left, top }) => `${left} ${top}`)
    expect(new Set(places).size).toBe(places.length)
    for (const { left, top } of stops) {
      expect(left + stopWidth).toBeLessThanOrEqual(width)
      expect(top + stopHeight).toBeLessThanOrEqual(height)
    }
  }
})

test('leads to the worst app from where somebody reaches it', () => {
  const worst = (internet: boolean) => {
    const map = example({ addresses: [served('photos', internet), served('wiki', true)], risks: { photos: 90 } })
    return layoutOf(map, 1056, map.worst as Stop).lines.filter(({ worst }) => worst).map(({ internet }) => internet ?? false)
  }
  expect(worst(false)).toEqual([false, false])
  expect(worst(true)).toEqual([true, true])
})
