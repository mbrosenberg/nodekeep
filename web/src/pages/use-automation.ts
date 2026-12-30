import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { MessageInitShape } from '@bufbuild/protobuf'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { api, Topic, useCall } from '../api'
import type { Run } from '../gen/nodekeep/v1/change_pb'
import type { JobSettings, Schedule, ScheduleSchema } from '../gen/nodekeep/v1/job_pb'
import { count } from '../ui/format'

export const useJobs = () => useCall(['jobs'], (signal) => api.listJobs({}, { signal }), { topics: [Topic.AUTOMATION, Topic.RUNS], every: 300 })
export const usePlaybooks = () => useCall(['playbooks'], (signal) => api.listPlaybooks({}, { signal }), { topics: [Topic.AUTOMATION, Topic.RUNS] })

/** What Nodekeep says about the text of a playbook, while the user writes it. */
export const useReading = (content: string) =>
  useQuery({
    queryKey: ['reading', content],
    queryFn: ({ signal }) => api.readPlaybook({ content }, { signal }),
    placeholderData: keepPreviousData,
    enabled: content !== '',
    gcTime: 0,
  })

export const weekdays = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']

/** Says when a job starts, such as "Sundays at 04:00". */
export function startsOf(schedule: Schedule | undefined): string {
  const when = schedule?.when
  switch (when?.case) {
    case 'everyHours':
      return when.value === 1 ? 'Every hour' : `Every ${count(when.value, 'hour')}`
    case 'newVersionOf':
      return `After a new version of ${when.value}`
    case 'daily': {
      const { days, time } = when.value
      return `${days.length === 0 ? 'Every day' : days.map((day) => (days.length === 1 ? `${weekdays[day]}s` : weekdays[day]?.slice(0, 3))).join(', ')} at ${time}`
    }
    default:
      return ''
  }
}

/** What the page about a job edits. */
export interface JobDraft {
  title: string
  on: boolean
  kind: 'daily' | 'hours' | 'version'
  time: string
  days: number[]
  hours: string
  app: string
  playbook: string
  variables: Record<string, string>
}

export function draftOf(settings: JobSettings | undefined): JobDraft {
  const when = settings?.schedule?.when
  return {
    title: settings?.title ?? '',
    on: settings?.on ?? true,
    kind: when?.case === 'everyHours' ? 'hours' : when?.case === 'newVersionOf' ? 'version' : 'daily',
    time: when?.case === 'daily' ? when.value.time : '02:00',
    days: when?.case === 'daily' ? when.value.days : [],
    hours: when?.case === 'everyHours' ? String(when.value) : '6',
    app: when?.case === 'newVersionOf' ? when.value : '',
    playbook: settings?.playbook ?? '',
    variables: settings?.variables ?? {},
  }
}

export function scheduleOf(draft: JobDraft): MessageInitShape<typeof ScheduleSchema> {
  switch (draft.kind) {
    case 'hours':
      return { when: { case: 'everyHours', value: Number(draft.hours) } }
    case 'version':
      return { when: { case: 'newVersionOf', value: draft.app } }
    case 'daily':
      return { when: { case: 'daily', value: { time: draft.time, days: draft.days } } }
  }
}

/** How long a run took, in milliseconds, or nothing while it goes on. */
export const lengthOf = (run: Run | undefined) => (run?.startTime && run.endTime ? timestampMs(run.endTime) - timestampMs(run.startTime) : undefined)
