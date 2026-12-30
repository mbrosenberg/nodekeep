import type { MessageInitShape } from '@bufbuild/protobuf'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { api, Topic, useCall } from '../api'
import type { JobSettings, ScheduleSchema } from '../gen/nodekeep/v1/job_pb'

export const useJobs = (enabled = true) => useCall(['jobs'], (signal) => api.listJobs({}, { signal }), { topics: [Topic.AUTOMATION, Topic.RUNS], every: 300, enabled })
export const usePlaybooks = (enabled = true) => useCall(['playbooks'], (signal) => api.listPlaybooks({}, { signal }), { topics: [Topic.AUTOMATION, Topic.RUNS], enabled })

/** What Nodekeep says about the text of a playbook, while the user writes it. */
export const useReading = (content: string) =>
  useQuery({
    queryKey: ['reading', content],
    queryFn: ({ signal }) => api.readPlaybook({ content }, { signal }),
    placeholderData: keepPreviousData,
    enabled: content !== '',
    gcTime: 0,
  })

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
