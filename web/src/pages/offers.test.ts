import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { ContainerSchema } from '../gen/nodekeep/v1/workload_pb'
import { powerOf } from './offers'

const words = (...containers: { state: string; failed?: boolean }[]) =>
  powerOf({ workload: 'photos', canStop: true, containers: containers.map((container) => create(ContainerSchema, container)) }).map(({ word }) => word)

test('offers first what somebody needs first', () => {
  expect(words({ state: 'running' }, { state: 'running' })).toEqual(['Restart', 'Stop'])
  expect(words({ state: 'exited' })).toEqual(['Start'])
  expect(words({ state: 'running' }, { state: 'exited' })).toEqual(['Restart', 'Stop', 'Start'])
  expect(words({ state: 'running' }, { state: 'exited', failed: true })).toEqual(['Start', 'Restart', 'Stop'])
})
