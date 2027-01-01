import type { MessageInitShape } from '@bufbuild/protobuf'
import type { JobSettings, Schedule, ScheduleSchema } from '../gen/nodekeep/v1/job_pb'
import { listOf } from '../ui/format'

/** When a job starts, as a form has it. */
export interface TimeDraft {
  kind: 'daily' | 'hours' | 'version' | 'hand'
  time: string
  days: number[]
  hours: string
  app: string
}

/** What a form knows about a job. */
export interface JobDraft extends TimeDraft {
  title: string
  playbook: string
  variables: Record<string, string>
}

const kinds = { daily: 'daily', everyHours: 'hours', newVersionOf: 'version', byHand: 'hand' } as const

export function timeOf(schedule: Schedule | undefined): TimeDraft {
  const when = schedule?.when
  return {
    kind: when?.case ? kinds[when.case] : 'daily',
    time: when?.case === 'daily' ? when.value.time : '04:30',
    days: when?.case === 'daily' ? when.value.days : [],
    hours: when?.case === 'everyHours' ? String(when.value) : '6',
    app: when?.case === 'newVersionOf' ? when.value : '',
  }
}

export const draftOf = (settings: JobSettings | undefined): JobDraft => ({
  ...timeOf(settings?.schedule),
  title: settings?.title ?? '',
  playbook: settings?.playbook ?? '',
  variables: settings?.variables ?? {},
})

export function scheduleOf({ kind, time, days, hours, app }: TimeDraft): MessageInitShape<typeof ScheduleSchema> {
  switch (kind) {
    case 'hours':
      return { when: { case: 'everyHours', value: Number(hours) } }
    case 'version':
      return { when: { case: 'newVersionOf', value: app } }
    case 'hand':
      return { when: { case: 'byHand', value: true } }
    case 'daily':
      return { when: { case: 'daily', value: { time, days } } }
  }
}

/** Says for example "At 00:00, 06:00, 12:00 and 18:00." */
export function hoursText(every: number) {
  const times = Array.from({ length: Math.ceil(24 / every) }, (_, index) => `${String(index * every).padStart(2, '0')}:00`)
  if (every === 1) return 'At every full hour.'
  return times.length > 6 ? `At ${times.slice(0, 3).join(', ')}, and so on.` : `At ${listOf(times)}.`
}

const weekdays = [1, 2, 3, 4, 5]

/** Which days the form offers as one answer. */
export const daysOf = (days: number[]) => (days.length === 0 || days.length === 7 ? 'all' : days.length === 5 && weekdays.every((day) => days.includes(day)) ? 'weekdays' : 'some')

/** The days that an answer stands for. Some days begin with Sunday. */
export const daysFor = (answer: string) => (answer === 'weekdays' ? weekdays : answer === 'some' ? [0] : [])
