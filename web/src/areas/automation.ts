import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { count, when } from '../ui/format'
import { type Area, type State, strong } from './area'

const jobs = { word: 'Show', subject: 'the jobs', link: { to: '/automation' } } as const

export const automation: Area = {
  title: 'Automation',
  icon: 'steps',
  link: { to: '/automation' },
  tabs: [
    { title: 'Jobs', link: { to: '/automation' } },
    { title: 'Playbooks', link: { to: '/automation/playbooks' } },
  ],
  look: ({ automation }) => {
    if (!automation) return
    const { jobs: number, failed, stuck } = automation
    const states: State[] = []
    const [last, ...others] = failed
    if (last) {
      const { name, title, runId, endTime, canRetry, wentBack } = last
      // Without a check, a job whose playbook is another one now would be refused. Its page has the button for that.
      const waits = stuck.some((job) => job.name === name)
      const at = endTime ? ` ${when(endTime)}` : ''
      states.push(
        others.length > 0
          ? { level: 'wrong', sentence: [strong(`${failed.length} of them`), ` failed, the last one${at}.`], action: jobs }
          : {
              level: 'wrong',
              sentence: [strong(title), ` failed${at}${wentBack ? ', and went back' : ''}.`],
              about: { kind: SubjectKind.JOB, name },
              action: waits ? { word: 'Show', subject: title, link: { to: '/automation/job', search: { name } } } : canRetry ? { word: 'Try again', subject: title, retry: runId } : { word: 'Run', subject: title, change: { case: 'runJob', value: { name } } },
            },
      )
    }
    for (const { name, title, problem } of stuck) {
      states.push({ level: 'look', sentence: [strong(title), ` does not start. ${problem}`], about: { kind: SubjectKind.JOB, name }, action: { word: 'Show', subject: title, link: { to: '/automation/job', search: { name } } } })
    }
    return { sentence: [`${count(number, 'job')}.`], more: ['None of them failed the last time.'], states }
  },
  owns: (change) => ['runJob', 'runPlaybook', 'checkPlaybook'].includes(change),
}
