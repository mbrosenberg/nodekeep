import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { api, Topic, useCall } from '../api'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { HistoryKind } from '../gen/nodekeep/v1/history_pb'
import { scheduleOf, type TimeDraft } from './job-draft'

const topics = [Topic.AUTOMATION, Topic.RUNS]

export const useJobs = (enabled = true) => useCall(['jobs'], (signal) => api.listJobs({}, { signal }), { topics, every: 60, enabled })
export const usePlaybooks = (enabled = true) => useCall(['playbooks'], (signal) => api.listPlaybooks({}, { signal }), { topics, enabled })
/** The playbooks that come with Nodekeep. They are the same for as long as it runs. */
export const useTemplates = () => useCall(['playbook-templates'], (signal) => api.listPlaybookTemplates({}, { signal }))

/** What Nodekeep says about the text of a playbook, while the user writes it. */
export const useReading = (content: string) =>
  useQuery({
    queryKey: ['reading', content],
    queryFn: ({ signal }) => api.readPlaybook({ content }, { signal }),
    placeholderData: keepPreviousData,
    enabled: content !== '',
    gcTime: 0,
  })

/** When a job would start. It is undefined while the form has no answer that makes sense. */
export const usePreview = (time: TimeDraft) => {
  const schedule = scheduleOf(time)
  return useQuery({
    queryKey: ['preview', schedule],
    queryFn: ({ signal }) => api.previewSchedule({ schedule }, { signal }),
    placeholderData: keepPreviousData,
    enabled: time.kind === 'daily' ? time.time !== '' : time.kind !== 'version' || time.app !== '',
    gcTime: 0,
  })
}

/** How many runs a page shows. */
export const shownRuns = 20

/** The last runs of a job. */
export const useRunsOfJob = (name: string) =>
  useCall(['runs-of-job', name], (signal) => api.listHistory({ subject: { kind: SubjectKind.JOB, name }, kind: HistoryKind.JOB, pageSize: shownRuns }, { signal }), { topics: [Topic.RUNS], enabled: name !== '' })

/** What has happened to a playbook lately: its runs, and everything that has changed it. */
export const useHistoryOfPlaybook = (name: string) =>
  useCall(['history-of-playbook', name], (signal) => api.listHistory({ subject: { kind: SubjectKind.PLAYBOOK, name }, pageSize: 100 }, { signal }), { topics: [Topic.RUNS], enabled: name !== '' })

/** How much there is on each tab. */
export const useAutomationCounts = () => {
  const jobs = useJobs().data?.jobs.length
  const own = usePlaybooks().data?.playbooks.length
  const templates = useTemplates().data?.templates.length
  return { Jobs: jobs, Playbooks: own === undefined || templates === undefined ? undefined : own + templates }
}
