import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { JobSchema } from '../gen/nodekeep/v1/automation_pb'
import { RunSchema } from '../gen/nodekeep/v1/change_pb'
import { HistoryEntrySchema } from '../gen/nodekeep/v1/history_pb'
import { daysOf, isFold, jobOf, keyOfRow } from './history-rows'

const at = (day: number, hour: number) => timestampFromDate(new Date(2020, 2, day, hour))
const entry = (title: string, time = at(3, 9), more: object = {}) => create(HistoryEntrySchema, { title, time, ...more })
const look = (title: string, time = at(3, 8)) => entry(title, time, { nothingNew: true })

test('puts what found nothing new at the end of its day, as one row', () => {
  const entries = [look('New versions', at(3, 12)), entry('Stop Photos'), look('New versions'), look('Doorbell'), look('New versions', at(2, 9))]
  const [third, second] = daysOf(entries, [])
  expect(third?.rows.map((row) => (isFold(row) ? row.text : row.title))).toEqual(['Stop Photos', '3 runs found nothing new: New versions 2 times and Doorbell once'])
  // One alone stays as it is.
  expect(second?.rows).toEqual([entries[4]])
  expect(daysOf(entries, [third?.key ?? ''])[0]?.rows).toHaveLength(4)
  expect(daysOf(entries, 'all')[0]?.rows).toHaveLength(4)
})

test('tells entries about the same run apart', () => {
  const run = create(RunSchema, { id: 'abc', title: 'Open the terminal' })
  expect(keyOfRow(entry('Open the terminal', at(3, 9), { run }))).toBe('abc')
  expect(keyOfRow(entry('Recorded the terminal', at(3, 9), { run }))).not.toBe('abc')
})

test('says which job has done something', () => {
  const by = (job: string) => entry('Look for new versions', at(3, 9), { run: create(RunSchema, { job }) })
  const jobs = [create(JobSchema, { name: 'versions', settings: { title: 'New versions' } })]
  expect(jobOf(by('versions'), jobs)).toBe('Job New versions')
  expect(jobOf(by('doorbell'), jobs)).toBe('Job doorbell')
  expect(jobOf(by(''), jobs)).toBe('Job')
})
