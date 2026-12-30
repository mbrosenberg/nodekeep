import { ButtonLink, ChangeButton } from '../ui/action'
import { bytes } from '../ui/format'
import { Note } from '../ui/parts'
import { partOf, useLoad } from './use-load'
import { useStorage } from './use-storage'

export const CleanUpNode = () => <ChangeButton word="Clean up" subject="the node" change={{ case: 'cleanUp', value: {} }} />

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
