import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { ContainerSchema, ContainerState, WorkloadSchema } from '../gen/nodekeep/v1/workload_pb'
import { stateOfAll } from './container-state'

const running = create(ContainerSchema, { state: ContainerState.RUNNING })
const stopped = create(ContainerSchema, { state: ContainerState.EXITED })
const failed = create(ContainerSchema, { state: ContainerState.EXITED, failed: true })
const restarting = create(ContainerSchema, { state: ContainerState.RESTARTING })

test.each([
  ['all of them run', [running, running], '', 'runs'],
  ['somebody has stopped it', [stopped, stopped], '', 'stopped'],
  ['somebody has stopped a part of it', [running, stopped], '', 'partly stopped'],
  ['a container has failed', [running, failed], 'It has ended with an error.', 'failed'],
  ['a container shows the problem', [running, restarting], 'It keeps restarting.', 'restarting'],
  ['only its address does not answer', [running, running], 'Nothing answers.', 'does not work'],
])('%s', (_, containers, problem, text) => {
  expect(stateOfAll(create(WorkloadSchema, { containers, problem })).text).toBe(text)
})
