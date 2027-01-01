import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { factsOf } from '../changes'
import { ChangeSchema, RunSchema, SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { HealthProblemKind } from '../gen/nodekeep/v1/node_pb'
import { GetOverviewResponseSchema } from '../gen/nodekeep/v1/overview_pb'
import { VpnState } from '../gen/nodekeep/v1/vpn_pb'
import { areaNames, areas, type AreaName } from '.'
import { lineOf, markOf, plain } from './area'

const today = new Date()
today.setHours(0, 5, 0, 0)
const time = timestampFromDate(today)

const fine: MessageInitShape<typeof GetOverviewResponseSchema> = {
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
  storage: { path: '/', fileSystems: 1, usedBytes: 41n, totalBytes: 100n },
  node: { hostName: 'pi5', bootTime: timestampFromDate(new Date(Date.now() - 41.5 * 86_400_000)) },
}

const overview = (different: MessageInitShape<typeof GetOverviewResponseSchema> = {}) => create(GetOverviewResponseSchema, { ...fine, ...different })

function says(name: AreaName, different: MessageInitShape<typeof GetOverviewResponseSchema> = {}) {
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

test('a line names the worst state, with what ends it', () => {
  const photos = { name: 'photos', title: 'Photos', runs: true }
  const recipes = { name: 'recipes', title: 'Recipes', runs: true }
  const updates = [{ workload: 'photos', patch }]
  expect(says('apps', { security: { updates } })).toBe('better | 2 run, Links is stopped by you. Photos 2.4.1 is there. | Update')
  expect(says('apps', { security: { updates: [...updates, { workload: 'recipes', patch }] } })).toBe('better | 2 run, Links is stopped by you. 2 apps have a newer version. | Update all')
  expect(says('apps', { security: { updates: [{ workload: 'photos', patch: { ...patch, doubt: 'Another signer.' } }] } })).toBe('better | 2 run, Links is stopped by you. A new version of Photos may be from somebody else. | Show')
  // One that does not run is not offered a new version.
  expect(says('apps', { security: { updates: [{ workload: 'links', patch }] } })).toBe('good | 2 run, Links is stopped by you.')
  expect(says('apps', { apps: { apps: [{ ...photos, problem: 'photos-db has ended with an error.', needsStart: true }, recipes] } })).toBe('wrong | Photos does not work. photos-db has ended with an error. | Start')
  expect(says('apps', { apps: { apps: [{ ...photos, problem: 'It does not answer.' }, { ...recipes, problem: 'It does not answer.' }] } })).toBe('wrong | 2 run. Photos and Recipes do not work. | Show')
  expect(says('apps', { apps: { apps: [{ ...photos, problem: 'photos-db waits for Media.', waitsForDisk: true }] } })).toBe('wrong | Photos does not work. photos-db waits for Media. | Show')
  expect(says('people', { people: { people: 3, groups: 3, newDevices: [{ id: 'd', browser: 'Safari on iPhone', person: { id: '2', name: 'Sam Example' } }] } })).toBe(
    'look | 3 people in 3 groups. Sam Example has signed in from a new device, Safari on iPhone. | Accept',
  )
  expect(says('secrets', { secrets: { secrets: 14, unused: 2, outdatedApps: [{ name: 'photos', title: 'Photos' }] } })).toBe('look | 14 secrets, 2 of them not in use. Photos still runs with an old value. | Restart')
  expect(says('security', { security: { scanTime: time, totals: { risk: 78, patchedRisk: 21 }, attackedId: 'CVE-2099-0101', attackedTitle: 'Photos', harmlessPatches: ['a', 'b'] } })).toBe(
    'wrong | Risk 78, and 21 with all patches. Attacks on CVE-2099-0101 in Photos are known. | Apply all patches',
  )
  expect(says('security', { security: { scanTime: time, totals: { risk: 60, patchedRisk: 60 }, otherPatches: 1 } })).toBe('look | Risk 60, and no patch makes it less. | Show')
  expect(says('backups', { backups: { places: 1, apps: 6, lastTime: time, failed: ['Photos'], onOneDisk: true } })).toBe('wrong | Backed up 6 apps today 00:05. The last backup of Photos has failed. | Back up')
  expect(says('automation', { automation: { jobs: 7, failed: [{ title: 'Release Recipes', endTime: time, canRetry: true, wentBack: true }] } })).toBe('wrong | 7 jobs. Release Recipes failed today 00:05, and went back. | Try again')
  expect(says('storage', { storage: { path: '/', usedBytes: 910n, totalBytes: 1000n, removableBytes: 84n, problems: [{ kind: HealthProblemKind.DISK_FULL, subjects: ['/'] }] } })).toBe('look | The disk is 91 % full. Clean up frees 84 B that nobody needs. | Clean up')
  expect(says('nodes', { node: { hostName: 'pi5', movedSettings: { address: '192.168.1.11' }, oldAddress: '192.168.1.10', newVersion: '1.19.0' } })).toBe(
    'wrong | pi5 has the address 192.168.1.11 now. All names still lead to 192.168.1.10, so no app opens. | Fix',
  )
})

test('a run takes the place of what it ends, and hides nothing else that is wrong', () => {
  const updates = [{ workload: 'photos', patch }]
  const run = create(RunSchema, { title: 'Update Photos', change: 'set_app_version', subjects: [{ kind: SubjectKind.WORKLOAD, name: 'photos' }], differences: [{ before: '2.4.0', after: '2.4.1' }] })
  const line = (different: MessageInitShape<typeof GetOverviewResponseSchema>, name: AreaName = 'apps') => {
    const { mark, sentence, action } = lineOf(areas[name], overview(different), [run])
    return [mark, plain(sentence), action?.word].filter(Boolean).join(' | ')
  }
  expect(line({ security: { updates } })).toBe('running | 2 run, Links is stopped by you. Photos is updating to 2.4.1.')
  expect(line({ apps: { apps: [{ name: 'recipes', title: 'Recipes', problem: 'It does not answer.' }, { name: 'photos', title: 'Photos', runs: true }] } })).toBe('wrong | Recipes does not work. It does not answer. | Restart')
  expect(line({}, 'people')).toBe('good | 3 people in 3 groups. Everyone has a passkey.')
  // A service of the platform belongs to the node.
  run.subjects = [{ ...run.subjects[0]!, name: 'traefik' }]
  expect(line({})).toBe('good | 2 run, Links is stopped by you.')
  expect(line({}, 'nodes')).toBe('running | pi5 is up for 41 days. Update Photos is running.')
})

test('only what is wrong or hurts has a mark, at the tab that shows it', () => {
  const all = overview({ network: { addresses: 2, silentDevices: ['nas.home.example.dev'], vpn: VpnState.SIGNED_OUT, firewall: true }, node: { hostName: 'pi5', newVersion: '1.19.0' } })
  expect(markOf(areas.network, all)).toBe('wrong')
  expect(['Overview', 'Addresses', 'Firewall', 'VPN'].map((tab) => markOf(areas.network, all, tab))).toEqual([undefined, 'wrong', undefined, 'look'])
  expect(markOf(areas.nodes, all)).toBeUndefined()
})

test('each state has an action and belongs to a tab that there is', () => {
  const all = overview({
    network: { overdueCertificates: ['a'], otherCertificates: ['b'], silentDevices: ['c'], vpn: VpnState.BROKEN, vpnEndTime: time, vpnMisled: true },
    people: { newDevices: [{ person: { id: '1' } }], withoutPasskey: [{ id: '1' }] },
    security: { scanTime: time, totals: { risk: 30 }, failedTargets: [{ id: 'x' }], hardeningChecked: true, openRules: 2, harmlessPatches: ['a'] },
    backups: { places: 1, problem: 'No.', failed: ['a'], secondProblem: 'No.', broken: ['a'], missing: ['a'], overdue: ['a'], onOneDisk: true },
    automation: { failed: [{ name: 'a' }], stuck: [{ name: 'b' }] },
    storage: { problems: Object.values(HealthProblemKind).filter((kind) => typeof kind === 'number').map((kind) => ({ kind })) },
    node: { brokenServices: [{ problem: 'No.' }], restartFor: ['a'], newVersion: '2', problems: [{ kind: HealthProblemKind.SERVICES, subjects: ['a', 'b'] }, { kind: HealthProblemKind.HEAT }] },
  })
  for (const name of areaNames) {
    const { look, tabs } = areas[name]
    for (const state of look(all)?.states ?? []) {
      expect(state.action, plain(state.sentence)).toBeDefined()
      if (state.tab) expect(tabs?.map(({ title }) => title)).toContain(state.tab)
    }
  }
})

test('each change that takes a while belongs to at most one area', () => {
  // These show themselves somewhere else, such as in the form that they come from.
  const elsewhere = ['undoRun', 'several', 'openTerminal']
  for (const { localName } of ChangeSchema.oneofs[0]!.fields) {
    const change = localName as NonNullable<Parameters<(typeof areas)['apps']['owns']>[0]>
    const run = create(RunSchema, { change })
    const owners = areaNames.filter((name) => areas[name].owns(change, run, overview()))
    expect(owners.length, change).toBeLessThanOrEqual(1)
    if (factsOf(change).doing && !factsOf(change).quick && !elsewhere.includes(change)) expect(owners, change).toHaveLength(1)
  }
})
