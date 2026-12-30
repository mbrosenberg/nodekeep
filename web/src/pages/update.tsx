import type { Workload } from '../gen/nodekeep/v1/workload_pb'
import { ChangeButton } from '../ui/action'
import { runs } from './container-state'
import { newVersionOf } from './patches'
import { MajorNote, ReleaseNotes } from './release-notes'
import { useScanTargets, useTargetsOf } from './vulnerabilities'

/** Says which newer version there is for a container, if there is one. */
export function NewerVersion({ container }: { container: string }) {
  const update = useTargetsOf([container]).find((target) => target.update)?.update
  if (!update) return null
  return (
    <span className={`${update.major ? 'text-medium' : 'text-primary'} block font-sans`}>
      {newVersionOf(update)}
      {update.major ? (
        <>
          . <MajorNote patch={update} />.
        </>
      ) : (
        <ReleaseNotes patch={update} />
      )}
    </span>
  )
}

/** Asks the registries at once whether there is a newer version. Without containers, of everything. */
export function CheckVersions({ containers }: { containers?: string[] }) {
  const targets = useTargetsOf(containers ?? []).map((target) => target.id)
  if (containers && targets.length === 0) return null
  return <ChangeButton word="Check" subject="for new versions" change={{ case: 'scan', value: { targets, versionsOnly: true } }} />
}

/** Gives all of some workloads that run the newer versions of their images, if there are at least two. */
export function UpdateAll({ workloads }: { workloads: Workload[] }) {
  const targets = useScanTargets().data?.targets.filter((target) => target.update && !target.update.major) ?? []
  const names = workloads.filter(({ name, containers }) => containers.some(runs) && targets.some((target) => target.workloads.includes(name))).map(({ name }) => name)
  if (names.length < 2) return null
  return <ChangeButton word="Update all" subject="with a newer version" change={{ case: 'updateWorkloads', value: { names } }} />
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
