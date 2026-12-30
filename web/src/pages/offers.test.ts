import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { ContainerSchema, ContainerState } from '../gen/nodekeep/v1/workload_pb'
import { powerOf } from './offers'

const { RUNNING, EXITED } = ContainerState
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
