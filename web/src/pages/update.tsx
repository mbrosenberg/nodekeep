import { type Patch, PatchKind } from '../gen/nodekeep/v1/security_pb'
import { ChangeButton } from '../ui/action'
import { useScanTargets } from './vulnerabilities'

/** The newer versions of the images that some containers have. */
function useUpdates(containers: string[]): Patch[] {
  const { data } = useScanTargets()
  return data?.targets.flatMap((target) => (target.update && target.containers.some((container) => containers.includes(container)) ? [target.update] : [])) ?? []
}

/** Says which newer version there is for a container, if there is one. */
export function NewerVersion({ container }: { container: string }) {
  const [update] = useUpdates([container])
  if (!update) return null
  return (
    <span className={`${update.major ? 'text-medium' : 'text-primary'} block font-sans`}>
      {update.kind === PatchKind.REBUILD ? `${update.to} was built again` : `${update.to} is there`}
      {update.major && ', with a new first number. Read its notes first.'}
    </span>
  )
}

interface UpdateButtonProps {
  /** What it is about, as the user knows it. */
  subject: string
  workload: string
  containers: string[]
  compact?: boolean
}

/** Gives an app or a service the newer versions of its images. One with a new first number has to wait until there is no other. */
export function UpdateButton({ subject, workload, containers, compact }: UpdateButtonProps) {
  const updates = useUpdates(containers)
  const small = updates.filter(({ major }) => !major)
  const patchIds = (small.length > 0 ? small : updates).map(({ id }) => id)
  if (patchIds.length === 0) return null
  return <ChangeButton word="Update" quiet={compact} subject={subject} change={{ case: 'applyPatches', value: { patchIds, workload } }} />
}
