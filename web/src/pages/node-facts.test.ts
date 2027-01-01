import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { ServicesOverviewSchema } from '../gen/nodekeep/v1/overview_pb'
import { ContainerState, WorkloadSchema } from '../gen/nodekeep/v1/workload_pb'
import { bitsOf, builtIn, hardwareOf, plainAddress, platformFact, servicesFact, shortModelOf, systemOf } from './node-facts'

test('a node has the names that people use', () => {
  expect([hardwareOf('Raspberry Pi 5 Model B Rev 1.0'), shortModelOf('Raspberry Pi 5 Model B Rev 1.0'), shortModelOf('NUC11ATKC4')]).toEqual(['Raspberry Pi 5 Model B', 'Raspberry Pi 5', 'NUC11ATKC4'])
  expect([systemOf('Debian GNU/Linux 13 (trixie)'), bitsOf('arm64'), bitsOf('arm'), plainAddress('192.168.1.20/24')]).toEqual(['Debian 13', '64 bit', '32 bit', '192.168.1.20'])
})

test('memory counts as it is built in', () => {
  const gigabyte = 1024 ** 3
  expect([8_331_030_528n, 16_868_573_184n, 440_000_000n].map((memory) => builtIn(memory) / gigabyte)).toEqual([8, 16, 0.5])
})

test('a service of the platform that somebody has stopped is no alarm', () => {
  const service = (title: string, state: ContainerState, more: { problem?: string; failed?: boolean } = {}) =>
    create(WorkloadSchema, { title, problem: more.problem, containers: [{ name: title, state, failed: more.failed }] })
  const { RUNNING, EXITED, RESTARTING } = ContainerState
  const traefik = service('Traefik', RUNNING)
  const stopped = service('CoreDNS', EXITED)
  expect(platformFact([traefik, service('OpenBao', RUNNING)])).toEqual({ value: '2 services run', more: 'What your apps need' })
  expect(platformFact([traefik, stopped])).toEqual({ value: '1 of 2 run', mark: 'off', more: 'CoreDNS is stopped' })
  expect(platformFact([stopped, stopped])).toMatchObject({ value: '0 of 2 run', more: '2 are stopped' })
  expect(platformFact([traefik, stopped, service('Pocket ID', EXITED, { failed: true })])).toEqual({ value: '1 of 3 run', mark: 'wrong', more: 'Pocket ID does not work' })
  expect(platformFact([service('OpenBao', RUNNING, { problem: 'It is sealed.' }), service('CoreDNS', RESTARTING)])).toEqual({ value: '0 of 2 run', mark: 'wrong', more: '2 do not work' })
})

test('all services have a use only if Nodekeep knows that', () => {
  const fact = (given: Exclude<MessageInitShape<typeof ServicesOverviewSchema>, { $typeName: string }>) => servicesFact(create(ServicesOverviewSchema, { running: 11, listening: 1, ...given }))
  expect(fact({})).toEqual({ value: '11 run, 1 listens', more: 'All have a use here' })
  expect(fact({ unknown: 3 })).toEqual({ value: '11 run, 1 listens', mark: 'none', more: '3 are unknown' })
  expect(fact({ unknown: 11, listening: 0, portsUnknown: true }).value).toBe('11 run, ports unknown')
  expect(fact({ unknown: 3, unneeded: ['smbd'], unneededStaying: 1 })).toMatchObject({ mark: 'better', more: '2 are not needed here' })
  expect(fact({ unneeded: ['smbd'], failed: ['fancontrol'] })).toMatchObject({ mark: 'wrong', more: 'fancontrol has failed' })
})
