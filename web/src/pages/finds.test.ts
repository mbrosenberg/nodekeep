import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { ListJobsResponseSchema, ListPlaybooksResponseSchema } from '../gen/nodekeep/v1/automation_pb'
import { GetBackupsResponseSchema } from '../gen/nodekeep/v1/backup_pb'
import { ListImagesResponseSchema, ListVolumesResponseSchema } from '../gen/nodekeep/v1/docker_pb'
import { GetNetworkResponseSchema } from '../gen/nodekeep/v1/network_pb'
import { ListServicesResponseSchema, ServiceState } from '../gen/nodekeep/v1/node_pb'
import { ListPeopleResponseSchema } from '../gen/nodekeep/v1/people_pb'
import { ListSecretsResponseSchema } from '../gen/nodekeep/v1/secret_pb'
import { ListVulnerabilitiesResponseSchema, TargetKind } from '../gen/nodekeep/v1/security_pb'
import { type ContainerSchema, ContainerState, ListWorkloadsResponseSchema } from '../gen/nodekeep/v1/workload_pb'
import { findsIn, grouped, type Known, matching, type Place } from './finds'

const pages: Place[] = [
  { title: 'Platform', kind: 'Nodes', link: { to: '/nodes/platform' } },
  { title: 'Firewall', kind: 'Network', link: { to: '/network/firewall' } },
]

const container = (name: string, runs = true): MessageInitShape<typeof ContainerSchema> => ({ name, state: runs ? ContainerState.RUNNING : ContainerState.EXITED })

const known: Known = {
  workloads: create(ListWorkloadsResponseSchema, {
    apps: [
      { name: 'photos-old', title: 'Photos of 2020', canStop: true, containers: [container('photos-old-web', false)] },
      { name: 'photos', title: 'Photos', canStop: true, containers: [container('photos-web'), container('photos-db', false)] },
    ],
    platform: [{ name: 'traefik', title: 'Traefik', canStop: false, containers: [container('traefik')] }],
    unmanaged: [container('wiki')],
  }),
  network: create(GetNetworkResponseSchema, { addresses: [{ title: 'Photos', route: { host: 'photos.home.example.test', app: 'photos' } }, { title: 'Nodekeep', route: { host: 'home.example.test' } }] }),
  secrets: create(ListSecretsResponseSchema, { secrets: [{ path: 'apps/photos', name: 'DB_PASSWORD', owner: 'Photos' }, { path: 'apps/recipes', name: 'DB_PASSWORD', owner: 'Recipes' }] }),
  people: create(ListPeopleResponseSchema, { people: [{ id: 'user-sam', name: 'Sam Example', username: 'sam', email: 'sam@example.com' }] }),
  jobs: create(ListJobsResponseSchema, { jobs: [{ name: 'scan', settings: { title: 'Nightly look' } }] }),
  playbooks: create(ListPlaybooksResponseSchema, { playbooks: [{ name: 'tidy-up', check: {} }, { name: 'new-disk', description: 'Prepare a disk' }] }),
  services: create(ListServicesResponseSchema, {
    services: [
      { name: 'ssh', description: 'Secure shell', state: ServiceState.RUNNING, canRestart: true },
      { name: 'smbd', description: 'Shares', state: ServiceState.STOPPED, canRestart: true, canStop: true },
    ],
  }),
  volumes: create(ListVolumesResponseSchema, { volumes: [{ name: 'photos_data', app: 'Photos', hasFiles: true }] }),
  images: create(ListImagesResponseSchema, { images: [{ id: 'sha256:0123456789abcdef', title: 'ghcr.io/example/photos:2.4.0', names: ['ghcr.io/example/photos:2.4.0'] }] }),
  backups: create(GetBackupsResponseSchema, { target: {}, items: [{ name: 'photos', title: 'Photos', present: true }, { name: 'shop', title: 'Shop' }] }),
  security: create(ListVulnerabilitiesResponseSchema, {
    targets: [
      { id: '@node', title: 'pi', kind: TargetKind.NODE },
      { id: 'photos:2', title: 'Photos', kind: TargetKind.APP, workloads: ['photos'], containers: ['photos-web'], update: { to: '2.5.0' } },
      { id: 'traefik:3', title: 'Traefik', kind: TargetKind.PLATFORM, workloads: ['traefik'], containers: ['traefik'], update: { to: '3.9.0', doubt: 'Somebody else has signed it.' } },
    ],
    vulnerabilities: [
      { id: 'CVE-2099-0101', package: 'openssl', target: '@node' },
      { id: 'CVE-2099-0101', package: 'openssl', target: 'photos:2' },
      { id: 'CVE-2099-0101', package: 'libssl3', target: 'photos:2' },
      { id: 'CVE-2099-0102', package: 'openssl', target: 'photos:2' },
    ],
    accepted: [{ id: 'CVE-2099-0103' }],
  }),
}
const all = findsIn(pages, known)
const titles = (text: string) => matching(all, text).map(({ title }) => title)
const found = (text: string) => matching(all, text).map(({ title, kind, detail }) => [title, kind, detail].filter(Boolean).join(', '))

test('finds everything by its name', () => {
  expect(found('photos')).toEqual([
    'Photos, App', 'Photos of 2020, App', 'photos-old-web, Container, Photos of 2020', 'photos-web, Container, Photos', 'photos-db, Container, Photos',
    'photos.home.example.test, Address, Photos', 'photos_data, Volume, Photos', 'DB_PASSWORD, Secret, Photos', 'ghcr.io/example/photos:2.4.0, Image',
    'Log of Photos of 2020, App', 'Log of Photos, App', 'Log of photos-web, Container', 'Log of photos-db, Container',
  ])
  expect(found('sam@example')).toEqual(['Sam Example, Person, sam@example.com'])
  expect(found('nightly')).toEqual(['Nightly look, Job'])
  expect(found('tidy')).toEqual(['tidy-up, Playbook'])
  expect(found('new-disk')).toEqual(['Prepare a disk, Playbook, new-disk'])
  expect(found('shell')).toEqual(['ssh, System service, Secure shell'])
  expect(found('network fire')).toEqual(['Firewall, Network'])
  expect(found('log traefik')).toEqual(['Log of Traefik, Platform service'])
})

test('finds each vulnerability and each package once', () => {
  expect(found('openssl')).toEqual(['openssl, Package, 2 CVEs', 'CVE-2099-0101, CVE, openssl, libssl3', 'CVE-2099-0102, CVE, openssl'])
  expect(found('2099-0103')).toEqual(['CVE-2099-0103, CVE, accepted'])
})

test('shows what begins with the text first, and pages and apps before the rest', () => {
  expect(titles('pl')).toEqual(['Platform', 'photos.home.example.test', 'home.example.test', 'Sam Example', 'ghcr.io/example/photos:2.4.0'])
  expect(titles('f')[0]).toBe('Firewall')
  expect(titles('secret db')).toEqual(['DB_PASSWORD', 'DB_PASSWORD'])
  expect(titles('')).toEqual([])
})

test('offers only what is possible now', () => {
  expect(titles('restart photos')).toEqual(['Restart Photos', 'Restart photos-web'])
  expect(titles('start photos')).toEqual(['Start Photos', 'Start Photos of 2020', 'Start photos-db'])
  expect(titles('stop')).toEqual(['Stop Photos', 'Stop photos-web', 'Stop wiki'])
  expect(titles('update')).toEqual(['Update Photos'])
  expect(titles('photos upd')).toEqual(['Update Photos'])
  expect(titles('start smb')).toEqual(['Start smbd'])
  expect(titles('restart ss')).toEqual(['Restart ssh'])
  expect(titles('run')).toEqual(['Run Nightly look', 'Run tidy-up'])
  expect(titles('backup photos')).toEqual(['Back up Photos'])
  expect(titles('back up shop')).toEqual([])
  expect(titles('scan')).toEqual(['Scan Photos', 'Scan Traefik', 'Scan everything', 'Scan the node'])
  expect(titles('check')).toEqual(['Check Photos', 'Check Traefik', 'Check tidy-up', 'Check Prepare a disk', 'Check for new versions', 'Check the hardening'])
  const actions = findsIn(pages, { workloads: known.workloads }).filter((find) => 'word' in find)
  expect(matching(actions, 'back up')).toEqual([])
})

test('makes the same change as the button', () => {
  expect(matching(all, 'restart photos')[0]).toMatchObject({ word: 'Restart', change: { case: 'restart', value: { workload: 'photos', container: '' } } })
  expect(matching(all, 'stop photos-web')[0]).toMatchObject({ change: { case: 'stop', value: { workload: 'photos', container: 'photos-web' } } })
  expect(matching(all, 'scan photos')[0]).toMatchObject({ change: { case: 'scan', value: { targets: ['photos:2'] } } })
})

test('is fast with many vulnerabilities', () => {
  const vulnerabilities = Array.from({ length: 5000 }, (_, index) => ({ id: `CVE-2099-${index}`, package: `package-${index % 300}`, target: '@node' }))
  const many = { ...known, security: create(ListVulnerabilitiesResponseSchema, { vulnerabilities }) }
  const begin = performance.now()
  const all = findsIn(pages, many)
  for (const text of ['c', 'cv', 'cve', 'cve-2099-4', 'package-7', 'nothing like that']) matching(all, text)
  expect(performance.now() - begin).toBeLessThan(500)
  expect(new Set(all.map(({ key }) => key)).size).toBe(all.length)
})

const groupsOf = (text: string) => grouped(matching(all, text)).map(({ group, finds }) => [group, finds.length])

test('puts the group first that has what fits best', () => {
  expect(groupsOf('photos').map(([group]) => group)).toEqual(['Places', 'Logs'])
  expect(groupsOf('restart')[0]?.[0]).toBe('Actions')
  expect(groupsOf('log of')[0]?.[0]).toBe('Logs')
  expect(groupsOf('nothing like that')).toEqual([])
})

test('shows a few of each group, and more of one if the others have none', () => {
  const many = Array.from({ length: 30 }, (_, index) => ({ id: `CVE-2099-${index}`, package: 'photos-lib', target: '@node' }))
  const all = findsIn(pages, { ...known, security: create(ListVulnerabilitiesResponseSchema, { vulnerabilities: many }) })
  const lengths = (text: string) => Object.fromEntries(grouped(matching(all, text)).map(({ group, finds }) => [group, finds.length]))
  expect(lengths('cve-')).toEqual({ Places: 12 })
  expect(lengths('photos')).toEqual({ Places: 10, Logs: 2 })
})
