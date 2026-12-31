import { ButtonLink, ChangeButton } from '../ui/action'
import { bytes } from '../ui/format'
import { Note } from '../ui/parts'
import { partOf, useLoad } from './use-load'
import { useNode } from './use-node'
import { useStorage } from './use-storage'

export const CleanUpNode = () => <ChangeButton word="Clean up" subject="the node" change={{ case: 'cleanUp', value: {} }} />

/** Says which disks are missing, while they are. */
export function MissingDisks() {
  const missing = useNode().data?.missingDisks ?? []
  return missing.map((name) => (
    <Note key={name} title={`The disk ${name} is missing`} action={<ButtonLink word="Show" label="Show the disks" to="/nodes/storage" />}>
      Connect it again. What needs it stands still until then, and then starts by itself.
    </Note>
  ))
}

/** Says that the disk has hardly any space, while that is so. */
export function DiskNote() {
  const load = useLoad({ every: 60 }).data
  const full = load !== undefined && partOf(load.diskUsedBytes, load.diskTotalBytes) >= load.nearlyFull
  const removable = useStorage(full).data?.removable ?? []
  if (!full) return null
  return (
    <Note
      tone="high"
      title="The disk is nearly full"
      action={
        <>
          {removable.length > 0 && <CleanUpNode />}
          <ButtonLink word="Show" label="Show what uses the disk" to="/nodes/storage" />
        </>
      }
    >
      {bytes(load.diskTotalBytes - load.diskUsedBytes)} of {bytes(load.diskTotalBytes)} are free. {removable.length === 0 && 'Remove what nobody needs, such as an old app with its data.'}
    </Note>
  )
}
