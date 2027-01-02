import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { factsOf } from '../changes'
import { ChangeSchema, RunSchema, SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { HealthProblemKind } from '../gen/nodekeep/v1/node_pb'
import { GetOverviewResponseSchema } from '../gen/nodekeep/v1/overview_pb'
import { Origin } from '../gen/nodekeep/v1/people_pb'
import { VpnState } from '../gen/nodekeep/v1/vpn_pb'
import { areaNames, areas, type AreaName } from '.'
import { lineOf, markOf, type Sentence } from './area'

const today = new Date()
today.setHours(0, 5, 0, 0)
const time = timestampFromDate(today)

type Facts = Exclude<MessageInitShape<typeof GetOverviewResponseSchema>, { $typeName: string }>

const fine: Facts = {
  apps: {
    apps: [
      { name: 'links', title: 'Links', stopped: true, stoppedBy: 'Alex Example (1)', stoppedByUser: true },
      { name: 'photos', title: 'Photos', runs: true },
      { name: 'recipes', title: 'Recipes', runs: true },
    ],
  },
  network: { addresses: 9, internetAddresses: 1, firewall: true, openPorts: 3 },
  people: { people: 3, groups: 3 },
  secrets: { secrets: 14, refusedReads: 0 },
  security: { scanTime: time, totals: { risk: 0 }, hardeningChecked: true },
  backups: { places: 2, apps: 6, lastTime: time, tested: true },
  automation: { jobs: 7 },
  storage: { mounts: [{ path: '/', usedBytes: 41n, totalBytes: 100n }] },
  node: { hostName: 'pi5', bootTime: timestampFromDate(new Date(Date.now() - 41.5 * 86_400_000)) },
}

const plain = (sentence: Sentence) => sentence.map((piece) => (typeof piece === 'string' ? piece : piece.text)).join('')

const overview = (different: Facts = {}) => create(GetOverviewResponseSchema, { ...fine, ...different })

function says(name: AreaName, different: Facts = {}) {
  const { mark, sentence, action } = lineOf(areas[name], overview(different))
  return [mark, plain(sentence), action?.word].filter(Boolean).join(' | ')
}

test('an area without a state says in a sentence or two how it is', () => {
  expect(areaNames.map((name) => says(name))).toEqual([
    'good | 2 run, Links is stopped by you.',
    'good | 9 addresses, 1 of them open to the internet. The firewall is on, and 3 ports are open at home.',
    'good | 3 people in 3 groups. Everyone has a passkey.',
    'good | 14 secrets, all in use. No read was refused this week.',
    'good | No vulnerability is known. The node keeps all rules of the hardening.',
    'good | Backed up 6 apps today 00:05, to 2 places. The restore test passed.',
    'good | 7 jobs. None of them failed the last time.',
    'good | The disk is 41 % full.',
    'good | pi5 is up for 41 days.',
  ])
})

test('an area that nobody can look at says so', () => {
  const nothing = create(GetOverviewResponseSchema, {})
  for (const name of areaNames) {
    expect(lineOf(areas[name], nothing)).toEqual({ mark: 'none', sentence: ['Nodekeep cannot find out now how this is.'] })
    expect(markOf(areas[name], nothing)).toBeUndefined()
  }
})

test('a new node says what it still needs', () => {
  expect(says('apps', { apps: {} })).toBe('better | You host no app yet. | Add app')
  expect(says('network', { network: { addresses: 2 } })).toBe('look | 2 addresses, none of them open to the internet. The firewall is off, so everyone at home reaches every port. | Turn on')
  expect(says('people', { people: { people: 1, groups: 1, withOnePasskey: [{ id: '1', name: 'Alex Example', own: true }] } })).toBe(
    'better | 1 person in 1 group. You have only one passkey. With a second one, you get in although you lose the first. | Make passkey link',
  )
  expect(says('security', { security: {} })).toBe('better | Nobody has looked for vulnerabilities yet. | Scan')
  expect(says('security', { security: { scanTime: time } })).toBe('better | No vulnerability is known. Nobody has checked yet how well Debian is protected. | Check')
  expect(says('backups', { backups: {} })).toBe('look | Nodekeep makes no backups yet. Choose where they go. | Add place')
})

const patch = { to: '2.4.1', harmless: true }
const device = { id: 'd', browser: 'Safari on iPhone', signInTime: time }

test('a line names the worst state, with what ends it', () => {
  const photos = { name: 'photos', title: 'Photos', runs: true }
  const recipes = { name: 'recipes', title: 'Recipes', runs: true }
  const updates = [{ workload: 'photos', title: 'Photos', patch }]
  expect(says('apps', { security: { updates } })).toBe('better | 2 run, Links is stopped by you. Photos 2.4.1 is there. | Update')
  expect(says('apps', { security: { updates: [...updates, { workload: 'recipes', patch }] } })).toBe('better | 2 run, Links is stopped by you. 2 apps have a newer version. | Update all')
  expect(says('apps', { security: { updates: [{ workload: 'photos', patch: { ...patch, doubt: 'Another signer.' } }] } })).toBe('better | 2 run, Links is stopped by you. A new version of Photos may be from somebody else. | Show')
  // One that does not run is not offered a new version.
  expect(says('apps', { security: { updates: [{ workload: 'links', patch }] } })).toBe('good | 2 run, Links is stopped by you.')
  expect(says('apps', { apps: { apps: [{ ...photos, problem: 'photos-db has ended with an error.', needsStart: true }, recipes] } })).toBe('wrong | Photos does not work. photos-db has ended with an error. | Start')
  expect(says('apps', { apps: { apps: [{ ...photos, problem: 'It does not answer.' }, { ...recipes, problem: 'It does not answer.' }] } })).toBe('wrong | 2 run. Photos and Recipes do not work. | Show')
  expect(says('apps', { apps: { apps: [{ ...photos, problem: 'photos-db waits for Media.', waitsForDisk: true }] } })).toBe('wrong | Photos does not work. photos-db waits for Media. | Show')
  expect(says('people', { people: { people: 3, groups: 3, newDevices: [{ person: { id: '2', name: 'Sam Example' }, device: { ...device, address: '192.168.1.37', origin: Origin.HOME } }] } })).toBe(
    'look | 3 people in 3 groups. Sam Example has signed in from a new device: Safari on iPhone, from 192.168.1.37 at home, today 00:05. | Accept',
  )
  const safe = { addresses: 2, firewall: true }
  expect(says('network', { network: { ...safe, refusingAddresses: ['photos.home.example.dev'] } })).toBe(
    'look | 2 addresses, none of them open to the internet. photos.home.example.dev is for home only, and has refused somebody who came through a tunnel or from a container. | Show',
  )
  expect(says('network', { network: { ...safe, vpn: VpnState.UNAPPROVED } })).toBe('look | 2 addresses, none of them open to the internet. An administrator of the VPN has to let the node in. | Show')
  expect(says('secrets', { secrets: { secrets: 14, unused: 2, outdatedApps: [{ name: 'photos', title: 'Photos' }] } })).toBe('look | 14 secrets, 2 of them not in use. Photos still runs with an old value. | Restart')
  expect(says('security', { security: { scanTime: time, totals: { risk: 78, patchedRisk: 21 }, attackedId: 'CVE-2099-0101', attackedTitle: 'Photos', harmlessPatches: ['a', 'b'] } })).toBe(
    'wrong | Risk 78, and 21 with all patches. Attacks on CVE-2099-0101 in Photos are known. | Apply all patches',
  )
  expect(says('backups', { backups: { places: 1, apps: 6, lastTime: time, failed: ['Photos'], onOneDisk: true } })).toBe('wrong | Backed up 6 apps today 00:05. The last backup of Photos has failed. | Back up')
  expect(says('automation', { automation: { jobs: 7, failed: [{ title: 'Release Recipes', endTime: time, canRetry: true, wentBack: true }] } })).toBe('wrong | 7 jobs. Release Recipes failed today 00:05, and went back. | Try again')
  expect(says('nodes', { node: { hostName: 'pi5', movedSettings: { address: '192.168.1.11' }, oldAddress: '192.168.1.10', newVersion: '1.19.0' } })).toBe(
    'wrong | pi5 has the address 192.168.1.11 now. All names still lead to 192.168.1.10, so no app opens. | Fix',
  )
})

test('a new version is that of the image that has one', () => {
  const sentenceFor = (...updates: { title: string; patch: object }[]) => says('apps', { security: { updates: updates.map((update) => ({ workload: 'photos', ...update })) } })
  const database = { title: 'Photos (postgres)', patch: { to: '18.2' } }
  expect(sentenceFor(database)).toBe('better | 2 run, Links is stopped by you. Photos (postgres) 18.2 is there. | Update')
  // Update leaves out a new first number if there is something else.
  expect(sentenceFor({ title: 'Photos', patch: { to: '3.0.0', major: true } }, database)).toBe('better | 2 run, Links is stopped by you. Photos (postgres) 18.2 is there. | Update')
  expect(sentenceFor(database, { title: 'Photos', patch })).toBe('better | 2 run, Links is stopped by you. Photos 2.4.1 is there. | Update')
})

test('a sign-in from the internet says where it came from, and is not accepted without a look', () => {
  const people = (own: boolean, origin: Origin) => ({ people: { people: 3, groups: 3, newDevices: [{ person: { id: '1', name: 'Alex Example', own }, device: { ...device, address: '203.0.113.24', origin } }] } })
  expect(says('people', people(true, Origin.INTERNET))).toBe('look | 3 people in 3 groups. You have signed in from a new device: Safari on iPhone, from 203.0.113.24 on the internet, today 00:05. | Show')
  expect(says('people', people(false, Origin.TUNNEL))).toMatch(/through a tunnel, today 00:05\. \| Show$/)
  expect(says('people', people(true, Origin.VPN))).toMatch(/over the VPN, today 00:05\. \| That was me$/)
  expect(lineOf(areas.people, overview(people(true, Origin.INTERNET))).action).toMatchObject({ link: { to: '/people/$id', params: { id: '1' } } })
})

test('a risk says what helps against it', () => {
  const risk = (security: { worstNeedsLook?: boolean; harmlessPatches?: string[] }) => says('security', { security: { scanTime: time, totals: { risk: 60, patchedRisk: 60 }, ...security } })
  expect(risk({})).toBe('look | Risk 60, and no patch makes it less. | Show')
  expect(risk({ harmlessPatches: ['a', 'b'] })).toBe('look | Risk 60, and no patch makes it less. | Show')
  expect(risk({ worstNeedsLook: true, harmlessPatches: ['a', 'b'] })).toBe('look | Risk 60. Have a look at the patch for it first. | Show')
  expect(lineOf(areas.security, overview({ security: { scanTime: time, totals: { risk: 60, patchedRisk: 60 }, worstNeedsLook: true } })).action).toMatchObject({ link: { to: '/security/patches' } })
})

test('a full disk says how full it is, and that of Debian offers a clean-up first', () => {
  const disks = [{ path: '/srv/media', usedBytes: 95n, totalBytes: 100n }, { path: '/', usedBytes: 910n, totalBytes: 1000n }]
  const media = { kind: HealthProblemKind.DISK_FULL, title: 'The disk “Media” is nearly full', subjects: ['/srv/media'] }
  const system = { kind: HealthProblemKind.DISK_FULL, title: 'The system disk is nearly full', subjects: ['/'] }
  const storage = (different: Facts['storage']) => says('storage', { storage: { mounts: disks, ...different } })
  expect(storage({})).toBe('good | The disk at /srv/media is 95 % full. It is the fullest of 2.')
  expect(storage({ problems: [media, system], removableBytes: 84n })).toBe('look | The disk is 91 % full. Clean up frees 84 B that nobody needs. | Clean up')
  expect(storage({ problems: [media] })).toBe('look | The disk at /srv/media is 95 % full. | Show')
  expect(storage({ problems: [system], removableBytes: 0n })).toBe('look | The disk is 91 % full. | Show')
  // It takes too long to find out how much that is.
  expect(storage({ problems: [system] })).toBe('look | The disk is 91 % full. | Clean up')
  expect(storage({ problems: [system, { kind: HealthProblemKind.DISK_FAILS, title: 'The disk “Media” is about to fail', text: 'It reports 214 damaged sectors.', subjects: ['media'] }] })).toMatch(/^wrong \| The disk “Media” is about to fail/)
})

test('a run takes the place of what it ends, and hides nothing else that is wrong', () => {
  const updates = [{ workload: 'photos', title: 'Photos', patch }]
  const run = create(RunSchema, { title: 'Update Photos', change: 'set_app_version', subjects: [{ kind: SubjectKind.WORKLOAD, name: 'photos' }], differences: [{ before: '2.4.0', after: '2.4.1' }] })
  const line = (different: Facts, name: AreaName = 'apps') => {
    const { mark, sentence, action } = lineOf(areas[name], overview(different), [run])
    return [mark, plain(sentence), action?.word].filter(Boolean).join(' | ')
  }
  expect(line({ security: { updates } })).toBe('running | 2 run, Links is stopped by you. Photos is updating to 2.4.1.')
  expect(line({ apps: { apps: [{ name: 'recipes', title: 'Recipes', problem: 'It does not answer.' }, { name: 'photos', title: 'Photos', runs: true }] } })).toBe('wrong | Recipes does not work. It does not answer. | Restart')
  expect(line({}, 'people')).toBe('good | 3 people in 3 groups. Everyone has a passkey.')
  // A service of the platform belongs to the node.
  for (const subject of run.subjects) subject.name = 'traefik'
  expect(line({})).toBe('good | 2 run, Links is stopped by you.')
  expect(line({}, 'nodes')).toBe('running | pi5 is up for 41 days. Update Photos is running.')
})

test('only what is wrong or hurts has a mark, at the tab that shows it', () => {
  const all = overview({ network: { addresses: 2, silentDevices: ['nas.home.example.dev'], vpn: VpnState.SIGNED_OUT, firewall: true }, node: { hostName: 'pi5', newVersion: '1.19.0' } })
  expect(markOf(areas.network, all)).toBe('wrong')
  expect(['Overview', 'Addresses', 'Firewall', 'VPN'].map((tab) => markOf(areas.network, all, tab))).toEqual([undefined, 'wrong', undefined, 'look'])
  expect(markOf(areas.nodes, all)).toBeUndefined()
})

test('a service that nobody needs is only advice', () => {
  const known = (...unneeded: string[]) => ({ services: { unneeded } })
  expect(says('nodes', known('rpcbind'))).toBe('better | pi5 is up for 41 days. Nothing here needs the service rpcbind. | Remove')
  expect(says('nodes', known('rpcbind', 'bluetooth'))).toMatch(/^better \| pi5 is up for 41 days\. .* are not needed here\. \| Show$/)
  expect([undefined, 'Services'].map((tab) => markOf(areas.nodes, overview(known('rpcbind')), tab))).toEqual([undefined, undefined])
})

test('a service that has failed is wrong, and whether somebody needs it decides what helps', () => {
  const failed = (...subjects: string[]) => ({ node: { hostName: 'pi5', problems: [{ kind: HealthProblemKind.SERVICES, title: 'The service smbd has failed', subjects }] } })
  expect(says('nodes', failed('smbd'))).toBe('wrong | pi5 is up. The service smbd has failed. | Restart')
  expect(['Overview', 'Services'].map((tab) => markOf(areas.nodes, overview(failed('smbd')), tab))).toEqual([undefined, 'wrong'])
  const both = { ...failed('smbd'), services: { unneeded: ['smbd'] } }
  expect(says('nodes', both)).toBe('wrong | pi5 is up. The service smbd has failed. Nothing here needs it. | Remove')
  // It has one state, and another one that nobody needs has its own.
  expect(areas.nodes.look(overview(both))?.states).toHaveLength(1)
  expect(areas.nodes.look(overview({ ...both, services: { unneeded: ['smbd', 'rpcbind'] } }))?.states.map(({ action }) => action?.subject)).toEqual(['smbd', 'rpcbind'])
  expect(says('nodes', { ...failed('smbd', 'cron'), services: { unneeded: ['smbd'] } })).toMatch(/^wrong .* \| Show$/)
})

test('each state has an action and belongs to a tab that there is', () => {
  const all = overview({
    network: { overdueCertificates: ['a'], otherCertificates: ['b'], silentDevices: ['c'], vpn: VpnState.BROKEN, vpnEndTime: time, vpnMisled: true, refusingAddresses: ['d'] },
    people: { newDevices: [{ person: { id: '1' }, device }], withoutPasskey: [{ id: '1' }] },
    security: { scanTime: time, totals: { risk: 30 }, failedTargets: [{ id: 'x' }], hardeningChecked: true, openRules: 2, harmlessPatches: ['a'] },
    backups: { places: 1, problem: 'No.', failed: ['a'], secondProblem: 'No.', broken: ['a'], missing: ['a'], overdue: ['a'], onOneDisk: true },
    automation: { failed: [{ name: 'a' }], stuck: [{ name: 'b' }] },
    storage: { problems: Object.values(HealthProblemKind).filter((kind) => typeof kind === 'number').map((kind) => ({ kind })) },
    node: { withoutDocker: true, brokenServices: [{ problem: 'No.' }], restartFor: ['a'], newVersion: '2', problems: [{ kind: HealthProblemKind.SERVICES, subjects: ['a', 'b'] }, { kind: HealthProblemKind.HEAT }] },
    services: { unneeded: ['a'] },
  })
  for (const name of areaNames) {
    const { look, tabs } = areas[name]
    for (const state of look(all)?.states ?? []) {
      expect(state.action, plain(state.sentence)).toBeDefined()
      if (state.tab) expect(tabs?.map(({ title }) => title)).toContain(state.tab)
    }
  }
})

test('a job that has failed, and needs a check now, leads to its page', () => {
  const failed = [{ name: 'release', title: 'Release Recipes', runId: 'a', endTime: time }]
  expect(says('automation', { automation: { jobs: 7, failed: [{ ...failed[0], canRetry: true }] } })).toMatch(/\| Try again$/)
  expect(says('automation', { automation: { jobs: 7, failed, stuck: [{ name: 'release', title: 'Release Recipes', problem: 'Check it first.' }] } })).toMatch(/\| Show$/)
})

test('each change that takes a while belongs to at most one area', () => {
  // These show themselves somewhere else, such as in the form that they come from.
  const elsewhere = ['undoRun', 'several', 'openTerminal']
  for (const { localName } of ChangeSchema.oneofs.flatMap(({ fields }) => fields)) {
    const change = localName as NonNullable<Parameters<(typeof areas)['apps']['owns']>[0]>
    const run = create(RunSchema, { change })
    const owners = areaNames.filter((name) => areas[name].owns(change, run, overview()))
    expect(owners.length, change).toBeLessThanOrEqual(1)
    if (factsOf(change).doing && !factsOf(change).quick && !elsewhere.includes(change)) expect(owners, change).toHaveLength(1)
  }
})
