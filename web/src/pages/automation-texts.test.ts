import { create } from '@bufbuild/protobuf'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { JobSchema, PlaybookVariableSchema, TaskEffect, VariableKind } from '../gen/nodekeep/v1/automation_pb'
import { HistoryOutcome } from '../gen/nodekeep/v1/history_pb'
import { nodeTime } from '../ui/node-time'
import { lookedOf, marksOf, nameForJob, noteOfTask, runsText, textOfMarks } from './automation-texts'

const now = Date.now()
const at = (hours: number) => timestampFromMs(now + hours * 3_600_000)

test('tells what was from what is planned', () => {
  const job = create(JobSchema, {
    recent: [{ time: at(-5), outcome: HistoryOutcome.NOTHING_NEW }, { time: at(-2), outcome: HistoryOutcome.FAILED, runId: 'a' }, { time: at(0), outcome: HistoryOutcome.RUNNING, runId: 'b' }],
    starts: [at(-0.01), at(6)],
  })
  const marks = marksOf(job, now)
  expect(marks.map(({ kind }) => kind)).toEqual(['ran', 'failed', 'planned'])
  expect(textOfMarks(marks, nodeTime('UTC'))).toMatch(/^Ran \S+ \d\d:\d\d\. Failed \S+ \d\d:\d\d\. Starts \S+ \d\d:\d\d\.$/)
  expect(textOfMarks([], nodeTime('UTC'))).toBe('Nothing in these 48 hours.')
  expect(runsText([job])).toBe('3 runs in the last 24 hours, 1 failed.')
})

test('a look that found nothing counts only if it was after the last run', () => {
  const look = { time: at(-2), outcome: HistoryOutcome.NOTHING_NEW }
  expect(lookedOf(create(JobSchema, { recent: [look] }))?.time).toEqual(look.time)
  expect(lookedOf(create(JobSchema, { recent: [look], lastRun: { startTime: at(-3) } }))?.time).toEqual(look.time)
  expect(lookedOf(create(JobSchema, { recent: [look], lastRun: { startTime: at(-1) } }))).toBeUndefined()
  expect(lookedOf(create(JobSchema, { recent: [{ ...look, runId: 'a' }] }))).toBeUndefined()
})

test('names a job after its app', () => {
  const variables = [create(PlaybookVariableSchema, { name: 'app', kind: VariableKind.APP })]
  const apps = [{ name: 'photos', title: 'Photos' }]
  expect(nameForJob('Update an app safely', variables, { app: 'photos' }, apps)).toBe('Update Photos safely')
  expect(nameForJob('Update an app safely', variables, {}, apps)).toBe('Update an app safely')
})

test('says how long a task waits, unless it matters more that it stays', () => {
  expect(noteOfTask({ effect: TaskEffect.UNSPECIFIED, waitSeconds: 60 })).toBe('Up to 1 min')
  expect(noteOfTask({ effect: TaskEffect.STAYS, waitSeconds: 60 })).toBe('Cannot be taken back')
  expect(noteOfTask({ effect: TaskEffect.UNSPECIFIED, waitSeconds: 0 })).toBe('')
})
