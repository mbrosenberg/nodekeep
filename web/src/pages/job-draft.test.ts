import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { ScheduleSchema } from '../gen/nodekeep/v1/job_pb'
import { daysFor, daysOf, hoursText, scheduleOf, timeOf } from './job-draft'

test.each([
  { when: { case: 'daily', value: { time: '03:15', days: [0, 6] } } },
  { when: { case: 'everyHours', value: 4 } },
  { when: { case: 'newVersionOf', value: 'photos' } },
  { when: { case: 'byHand', value: true } },
] as const)('keeps $when.case', ({ when }) => {
  const schedule = create(ScheduleSchema, { when: when.case === 'daily' ? { case: 'daily', value: { time: when.value.time, days: [...when.value.days] } } : when })
  expect(create(ScheduleSchema, scheduleOf(timeOf(schedule)))).toEqual(schedule)
})

test('says at which hours something starts', () => {
  expect([1, 5, 6, 2, 24].map(hoursText)).toEqual(['At every full hour.', 'At 00:00, 05:00, 10:00, 15:00 and 20:00.', 'At 00:00, 06:00, 12:00 and 18:00.', 'At 00:00, 02:00, 04:00, and so on.', 'At 00:00.'])
})

test.each(['all', 'weekdays', 'some'])('knows the days of %s again', (answer) => expect(daysOf(daysFor(answer))).toBe(answer))
