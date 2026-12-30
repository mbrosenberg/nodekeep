import { Link } from '@tanstack/react-router'
import { ChangeButton } from '../ui/action'
import { bytes } from '../ui/format'
import { Note } from '../ui/parts'
import { partOf, useLoad } from './use-load'

export const CleanUpNode = () => <ChangeButton word="Clean up" subject="the node" change={{ case: 'cleanUp', value: {} }} />

/** Says that the disk has hardly any space, while that is so. */
export function DiskNote() {
  const load = useLoad({ every: 60 }).data
  if (!load || partOf(load.diskUsedBytes, load.diskTotalBytes) < load.nearlyFull) return null
  return (
    <Note tone="high" title="The disk is nearly full" action={<CleanUpNode />}>
      {bytes(load.diskTotalBytes - load.diskUsedBytes)} of {bytes(load.diskTotalBytes)} are free. Look at{' '}
      <Link to="/nodes/storage" className="link">
        what uses the space
      </Link>
      .
    </Note>
  )
}
