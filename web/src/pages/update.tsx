import { ChangeButton } from '../ui/action'
import { majorNote, newVersionOf } from './patches'
import { useTargetsOf } from './vulnerabilities'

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

/** Asks the registries at once whether there is a newer version. Without containers, of everything. */
export function CheckVersions({ containers }: { containers?: string[] }) {
  const targets = useTargetsOf(containers ?? []).map((target) => target.id)
  if (containers && targets.length === 0) return null
  return <ChangeButton word="Check" subject="for new versions" change={{ case: 'scan', value: { targets, versionsOnly: true } }} />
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
