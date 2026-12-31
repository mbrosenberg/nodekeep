import type { Disk, DiskPart } from '../gen/nodekeep/v1/node_pb'
import { bytes } from '../ui/format'

/** Returns for example "USB disk, 1.8 TB", or "USB disk Example Portable, 1.8 TB" with its model. */
export const titleOf = (disk: Disk, model = '') => `${`${disk.title} ${model}`.trim()}, ${bytes(disk.sizeBytes)}`

/** Tells the disks apart that somebody can put into use. It is empty for all others. */
export const keyOf = (disk: Disk) => disk.id || (disk.parts.find((part) => part.uuid)?.uuid ?? '')

/** Returns for example "“films” with 340 GB of files, ext4". */
export const contentOf = ({ usedBytes, sizeBytes, fileSystem, label }: DiskPart) =>
  `${label ? `“${label}”` : 'a partition'} with ${usedBytes === undefined ? bytes(sizeBytes) : `${bytes(usedBytes)} of files`}, ${fileSystem || 'of an unknown kind'}`
