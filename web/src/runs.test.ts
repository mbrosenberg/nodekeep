import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { RunSchema, RunStatus, StepStatus } from './gen/nodekeep/v1/change_pb'
import { inProgress, stepOf } from './runs'

const { DONE, RUNNING, PENDING } = StepStatus
const run = (id: string, more: MessageInitShape<typeof RunSchema> = {}) => create(RunSchema, { id, status: RunStatus.RUNNING, ...more })
const ids = (...news: ReturnType<typeof run>[][]) => news.reduce<ReturnType<typeof inProgress>>(inProgress, []).map(({ id }) => id)

test('has only the runs in progress, each of them once', () => {
  expect(ids([run('1'), run('2', { status: RunStatus.SUCCEEDED })], [run('3'), run('1')])).toEqual(['1', '3'])
  expect(ids([run('1'), run('2')], [], [run('1', { status: RunStatus.FAILED })])).toEqual(['2'])
})

test('leaves out what another run has started', () => {
  expect(ids([run('1'), run('2', { parentRunId: '1' })])).toEqual(['1'])
})

test('is at a step that there is', () => {
  const at = (...steps: StepStatus[]) => stepOf(run('1', { steps: steps.map((status) => ({ status })) }))
  expect([at(DONE, DONE, RUNNING, PENDING), at(PENDING, PENDING), at(DONE, DONE), at()]).toEqual([3, 1, 2, 0])
})
