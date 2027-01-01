import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { type RunSchema, RunStatus, StepStatus } from '../gen/nodekeep/v1/change_pb'
import { HistoryEntrySchema } from '../gen/nodekeep/v1/history_pb'
import { activitiesIn } from './activities'

const { DONE, RUNNING, PENDING } = StepStatus
const entry = (run?: MessageInitShape<typeof RunSchema>) => create(HistoryEntrySchema, { run })
const running = (id: string, ...steps: StepStatus[]) => ({ id, title: `Run ${id}`, status: RunStatus.RUNNING, steps: steps.map((status) => ({ status })) })

test('has only the runs in progress, and says at which step they are', () => {
  expect(activitiesIn([entry(), entry(running('1', DONE, DONE, RUNNING, PENDING)), entry({ id: '2', status: RunStatus.SUCCEEDED })])).toEqual([{ id: '1', title: 'Run 1', steps: 4, step: 3 }])
})

test('leaves out what another run has started, and names each run once', () => {
  expect(activitiesIn([entry(running('1', RUNNING)), entry({ ...running('2', RUNNING), parentRunId: '1' }), entry(running('1', RUNNING))]).map(({ id }) => id)).toEqual(['1'])
})

test('is at a step that there is', () => {
  expect(activitiesIn([entry(running('1', PENDING, PENDING)), entry(running('2', DONE, DONE)), entry(running('3'))]).map(({ step }) => step)).toEqual([1, 2, 0])
})
