import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { PortProtocol } from '../gen/nodekeep/v1/firewall_pb'
import { NodeServiceSchema, ServiceState, ServiceVerdict } from '../gen/nodekeep/v1/node_pb'
import { Reach } from '../gen/nodekeep/v1/security_pb'
import { isWanted, readServiceFilter } from './service-filter'
import { actionOf, adviceOf, byVerdict, cvesText, plainVersion, portsText, reachOf, stateOfService, summaryOf, whatListens, whatRemoveDoes, whoNeeds } from './service-texts'

type Given = Exclude<MessageInitShape<typeof NodeServiceSchema>, { $typeName: string }>

const ago = (days: number) => timestampFromDate(new Date(Date.now() - (days + 0.5) * 86_400_000))
const service = (given: Given = {}) =>
  create(NodeServiceSchema, { name: 'smbd', description: 'Samba SMB Daemon', state: ServiceState.RUNNING, verdict: ServiceVerdict.NEEDED, canStop: true, canRestart: true, package: 'samba', packageVersion: '2:4.22.4+dfsg-1', ...given })

const tcp = { port: 111, protocol: PortProtocol.TCP, reach: Reach.CONTAINERS }
const udp = { port: 111, protocol: PortProtocol.UDP, reach: Reach.HOME }
const unneeded = service({ verdict: ServiceVerdict.NOT_NEEDED, reason: 'Nothing is shared', ports: [tcp], removal: { packages: ['samba', 'samba-libs', 'libldb2'], sizeBytes: 38_095_872n } })
const stuck = service({ verdict: ServiceVerdict.NOT_NEEDED, reason: 'No printer is set up', removal: { blocked: 'The package cups is on hold.' } })
const unknown = service({ verdict: ServiceVerdict.UNKNOWN, reason: 'Nodekeep does not know who uses it' })
const unchecked = service({ name: 'cron', verdict: ServiceVerdict.UNCHECKED, reason: 'Nodekeep could not check who uses it', package: '', packageUnknown: true, portsUnknown: true })

test('ports have their protocol only where that is unusual', () => {
  expect([portsText(service({ ports: [tcp] }).ports), portsText(service({ ports: [udp] }).ports), portsText(service({ ports: [tcp, udp, { ...tcp, port: 22 }] }).ports)]).toEqual(['111', '111 UDP', '111 TCP + UDP, 22'])
  expect([reachOf([]).short, reachOf(service({ ports: [tcp] }).ports).short, reachOf(service({ ports: [tcp, udp] }).ports).short]).toEqual(['', 'closed by the firewall', 'open at home'])
  expect(whatListens(service())).toBe('No port that others could reach.')
  expect(whatListens(unneeded)).toBe('Port `111`. The firewall keeps it closed for all other devices.')
})

test('a version is the one that its makers know', () => {
  expect(['2:4.22.4+dfsg-1', '257.9-1', '1:10.0p1-7', '5:29.1.3-1~debian.13~trixie', '3.0pl1-197'].map(plainVersion)).toEqual(['4.22.4', '257.9', '10.0p1', '29.1.3', '3.0pl1'])
})

test('a service says who needs it, and what is known about it', () => {
  expect(whoNeeds(unneeded)).toBe('Nothing is shared. It belongs to the package `samba`.')
  expect(whoNeeds(stuck)).toBe('Nothing. No printer is set up. It belongs to the package `samba`.')
  expect(whoNeeds(service({ reason: 'Apps', neededBy: ['The app Films', 'The app Photos'], package: '' }))).toBe('The app Films and The app Photos. It belongs to no package of Debian.')
  expect(whoNeeds(service({ verdict: ServiceVerdict.UNKNOWN, reason: 'Nodekeep does not know who uses it', neededBy: ['the job Sync'], installedTime: timestampFromDate(new Date(2020, 2, 2)) }))).toBe(
    'Nodekeep does not know who uses it. It may be for the job Sync. This version of the package `samba` came on 2 March 2020.',
  )
  expect([undefined, 0, 1, 2].map((vulnerabilities) => cvesText(service({ vulnerabilities })))).toEqual(['Nobody has scanned the node yet.', 'None is known in `samba 4.22.4`.', '1 is known in `samba 4.22.4`.', '2 are known in `samba 4.22.4`.'])
  expect(stateOfService(service({ since: ago(41) }))).toEqual({ mark: 'good', text: 'Runs', since: 'for 41 days' })
  expect(stateOfService(service({ state: ServiceState.STOPPED })).since).toBeUndefined()
})

test('advice follows from the verdict, and promises only what Nodekeep can do', () => {
  expect(adviceOf(unneeded)).toBe('Nothing here needs smbd, so remove it. One program less listens.')
  expect(adviceOf(stuck)).toBe('Nothing here needs smbd, but Nodekeep cannot remove it. The package cups is on hold. You can stop it.')
  expect(adviceOf(unknown)).toContain('If you do not use it, stop it.')
  expect(adviceOf(service({ state: ServiceState.FAILED }))).toContain('Restart it.')
  expect(adviceOf({ ...unchecked, state: ServiceState.FAILED })).toContain('Restart it.')
  expect(adviceOf(service())).toBe('Leave it as it is.')
  expect(whatRemoveDoes(unneeded)).toBe('Removes `samba` and 2 packages that nothing else needs, 36 MB. Nothing listens on `111` any more. Its settings and data stay. Nodekeep keeps the packages for 30 days, and Undo installs them again.')
  expect(whatRemoveDoes(service({ removal: { packages: ['samba', 'libldb2'], services: ['nmbd'], sizeBytes: 1024n } }))).toMatch(/^Removes `samba` and `libldb2`, 1\.0 KB\. nmbd goes with it\. Its settings/)
})

test('a row has the action that its state and its verdict call for', () => {
  const word = (given: Given) => actionOf(service(given))?.word
  expect(actionOf(unneeded)?.word).toBe('Remove')
  expect(actionOf(stuck)?.word).toBe('Stop')
  expect(actionOf(unknown)?.word).toBe('Stop')
  expect(word({ verdict: ServiceVerdict.UNKNOWN, canStop: false, canRestart: false })).toBeUndefined()
  expect(word({ verdict: ServiceVerdict.UNKNOWN, state: ServiceState.FAILED })).toBe('Restart')
  expect(word({ state: ServiceState.STOPPED })).toBe('Start')
  expect(word({ canStop: false })).toBe('Restart')
})

test('what nobody could find out is no answer, and no reason to stop something', () => {
  expect(actionOf(unchecked)?.word).toBe('Restart')
  expect(adviceOf(unchecked)).toContain('leave it as it is')
  expect(whoNeeds(unchecked)).toBe('Nodekeep could not check who uses it. Nodekeep could not find out its package.')
  expect(whatListens(unchecked)).toBe('Nodekeep could not find out its ports.')
  expect(whatListens({ ...unchecked, ports: unneeded.ports })).toBe('Port `111`. The firewall keeps it closed for all other devices. There can be more.')
  expect(summaryOf([unchecked])).toEqual(['1 program of Debian. 1 runs, but Nodekeep could not find out which ones listen on the network', ''])
})

test('what has failed comes first, and then what nobody needs', () => {
  const names = byVerdict([service({ name: 'a' }), { ...unknown, name: 'b' }, { ...unneeded, name: 'c' }, service({ name: 'd', state: ServiceState.FAILED }), { ...unchecked, name: 'e' }]).map(({ name }) => name)
  expect(names).toEqual(['d', 'c', 'e', 'b', 'a'])
  expect(summaryOf([service(), unneeded, stuck])).toEqual(['3 programs of Debian. 3 run, 1 listens on the network', '2 are not needed here'])
  expect(summaryOf([service()])[1]).toBe('')
})

test('a search looks at the name and at what it does', () => {
  const samba = service({ purpose: 'Shares folders with other devices' })
  expect([isWanted(samba), isWanted(samba, 'folders smb'), isWanted(samba, 'printer')]).toEqual([true, true, false])
  expect(readServiceFilter({ text: 'x', only: 'listen' })).toEqual({ text: 'x', only: 'listen' })
  expect(readServiceFilter({ only: 'nonsense' })).toEqual({ text: undefined, only: undefined })
})
