import { ChangeButton } from '../ui/action'
import { majorNote, newVersionOf, useTargetsOf } from './vulnerabilities'

/** Says which newer version there is for a container, if there is one. */
export function NewerVersion({ container }: { container: string }) {
  const update = useTargetsOf([container]).find((target) => target.update)?.update
  if (!update) return null
  return (
    <span className={`${update.major ? 'text-medium' : 'text-primary'} block font-sans`}>
      {newVersionOf(update)}
      {update.major && `. ${majorNote}.`}
    </span>
  )
}

interface UpdateButtonProps {
  /** What it is about, as the user knows it. */
  subject: string
  workload: string
  containers: string[]
  /** The only service of the workload that gets a newer version. */
  service?: string
  quiet?: boolean
}

/** Gives an app or a service the newer versions of its images, if there are any. */
export function UpdateButton({ subject, workload, containers, service, quiet }: UpdateButtonProps) {
  if (!useTargetsOf(containers).some((target) => target.update)) return null
  return <ChangeButton word="Update" quiet={quiet} subject={subject} change={{ case: 'setAppVersion', value: { app: workload, service } }} />
}
