import type { Job } from '../gen/nodekeep/v1/automation_pb'
import { ButtonLink, ChangeButton } from '../ui/action'

/** Turns the time of a job on or off. One without a time has nothing to turn off. */
export function PowerOfJob({ job: { name, settings }, kind }: { job: Job; kind?: 'outlined' }) {
  if (!settings || settings.schedule?.when.case === 'byHand') return null
  const { title, on, schedule, playbook, variables } = settings
  return <ChangeButton word={on ? 'Turn off' : 'Turn on'} kind={kind} subject={title} change={{ case: 'saveJob', value: { name, settings: { title, on: !on, schedule, playbook, variables } } }} />
}

/** What else somebody can do with a job in a list. */
export function JobMenu({ job }: { job: Job }) {
  return (
    <>
      <ButtonLink word="Change" label={`Change ${job.settings?.title}`} to="/automation/job/change" search={{ name: job.name }} />
      <PowerOfJob job={job} />
    </>
  )
}

/** Removes a job. Its own page makes no sense after that, and is left. */
export const RemoveJob = ({ job: { name, settings }, leave }: { job: Job; leave?: boolean }) => <ChangeButton word="Remove" subject={settings?.title ?? name} change={{ case: 'removeJob', value: { name } }} then={leave ? { leave: { to: '/automation' } } : undefined} />
