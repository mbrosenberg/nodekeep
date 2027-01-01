import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { RunSchema, RunStatus, StepStatus } from '../gen/nodekeep/v1/change_pb'
import { outcomeOf } from './run-end'

test('says at which step a run has failed, why, and what is as before', () => {
  const run = create(RunSchema, {
    status: RunStatus.FAILED,
    summary: 'Recipes did not answer.',
    steps: [{ status: StepStatus.UNDONE }, { status: StepStatus.FAILED }, { status: StepStatus.PENDING }, { status: StepStatus.DONE, goesBack: true, result: 'Recipes runs with 1.9.2 again.' }],
  })
  expect(outcomeOf(run)).toEqual({ mark: 'wrong', title: 'Failed at step 2 of 3', reason: 'Recipes did not answer.', back: 'Recipes runs with 1.9.2 again.' })
})

test('says what has come out of a run', () => {
  expect(outcomeOf(create(RunSchema, { status: RunStatus.SUCCEEDED, summary: 'Backed up 6 apps.' }))).toEqual({ mark: 'done', title: 'Backed up 6 apps' })
  expect(outcomeOf(create(RunSchema, { status: RunStatus.SUCCEEDED })).title).toBe('Done')
})
