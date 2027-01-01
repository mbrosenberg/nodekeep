import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { NodeServiceSchema, ServiceState } from '../gen/nodekeep/v1/node_pb'
import { ContainerHealth, ContainerSchema, ContainerState } from '../gen/nodekeep/v1/workload_pb'
import { neededOf, partOf, powerOf, powerOfService } from './offers'

const { RUNNING, RESTARTING, EXITED } = ContainerState
const words = (...containers: { state: ContainerState; failed?: boolean }[]) =>
  powerOf({ workload: 'photos', canStop: true, containers: containers.map((container) => create(ContainerSchema, container)) }).map(({ word }) => word)

test('offers first what somebody needs first', () => {
  expect(words({ state: RUNNING }, { state: RUNNING })).toEqual(['Restart', 'Stop'])
  expect(words({ state: EXITED })).toEqual(['Start'])
  expect(words({ state: RUNNING }, { state: EXITED })).toEqual(['Restart', 'Stop', 'Start'])
  expect(words({ state: RUNNING }, { state: EXITED, failed: true })).toEqual(['Start', 'Restart', 'Stop'])
})

test('starts an app without containers only if they come back with that', () => {
  const none = { workload: 'photos', canStop: true, containers: [] }
  expect(powerOf(none)).toEqual([])
  expect(powerOf({ ...none, gone: true }).map(({ word }) => word)).toEqual(['Start'])
})

test('has in a row only what its state calls for, and the rest in its menu', () => {
  const rowOf = (broken: boolean, ...containers: { state: ContainerState; health?: ContainerHealth; failed?: boolean }[]) => {
    const powered = { workload: 'photos', canStop: true, broken, containers: containers.map((container) => create(ContainerSchema, container)) }
    return (['row', 'menu'] as const).map((part) => partOf(powerOf(powered), part, neededOf(powered)).map(({ word }) => word))
  }
  expect(rowOf(false, { state: RUNNING }, { state: RUNNING })).toEqual([[], ['Restart', 'Stop']])
  expect(rowOf(false, { state: EXITED })).toEqual([['Start'], []])
  expect(rowOf(false, { state: RUNNING }, { state: EXITED, failed: true })).toEqual([['Start'], ['Restart', 'Stop']])
  expect(rowOf(false, { state: RUNNING }, { state: EXITED })).toEqual([['Start'], ['Restart', 'Stop']])
  expect(rowOf(false, { state: RUNNING, health: ContainerHealth.UNHEALTHY })).toEqual([['Restart'], ['Stop']])
  expect(rowOf(false, { state: RESTARTING })).toEqual([['Restart'], ['Stop']])
  // Such as one whose address does not answer.
  expect(rowOf(true, { state: RUNNING })).toEqual([['Restart'], ['Stop']])
})

test('offers for a service only what its state and its rights allow', () => {
  const wordsOf = (state: ServiceState, canStop = true) => powerOfService(create(NodeServiceSchema, { name: 'ssh', state, canRestart: true, canStop })).map(({ word }) => word)
  expect(wordsOf(ServiceState.RUNNING)).toEqual(['Restart', 'Stop'])
  expect(wordsOf(ServiceState.RUNNING, false)).toEqual(['Restart'])
  expect(wordsOf(ServiceState.STOPPED)).toEqual(['Start'])
  expect(wordsOf(ServiceState.FAILED)).toEqual(['Restart', 'Stop'])
})
