import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { type ScanTarget, type VersionCheck, VersionState } from '../gen/nodekeep/v1/security_pb'
import { dayOf, when } from '../ui/format'
import { newVersionOf } from './patches'

/** What somebody can do to know the newest version, or to get it. */
export type Remedy = 'token' | 'tag' | 'database'

export interface NewestVersion {
  title: string
  /** What there is to say besides. */
  text: string
  /** Whether Nodekeep does not know the newest version. */
  unknown?: boolean
  remedy?: Remedy
}

/** Returns for example "28 December", or "today 03:40". */
function since(at: Timestamp) {
  const day = dayOf(at)
  return /\d/.test(day) ? day : when(at)
}

const checkedAt = ({ checkTime }: VersionCheck) => (checkTime ? `Checked ${when(checkTime)}` : '')

/** Puts sentences next to each other, of which some are empty. A single one stays as it is. */
function sentences(...parts: string[]) {
  const all = parts.filter(Boolean)
  return all.length > 1 ? all.map((part) => part.replace(/\.?$/, '.')).join(' ') : (all[0] ?? '')
}

/** Says what Nodekeep knows about the newest version of an image. It is nothing for an image without a check. */
export function newestVersionOf({ image, update, versionCheck: check }: ScanTarget): NewestVersion | undefined {
  if (!check) return
  if (check.state === VersionState.UNCHECKED) {
    const last = check.checkTime ?? check.failTime
    // An answer from before can still be the way to a newer version.
    return { title: `Not checked${last ? ` since ${since(last)}` : ''}`, text: sentences(update ? newVersionOf(update) : '', check.reason), unknown: true, remedy: check.token ? 'token' : undefined }
  }
  const movable = check.movable ? 'database' : undefined
  const incomparable = check.state === VersionState.INCOMPARABLE
  if (update) return { title: newVersionOf(update), text: incomparable ? check.reason : sentences(checkedAt(check), check.otherData), remedy: incomparable ? 'tag' : movable }
  switch (check.state) {
    case VersionState.INCOMPARABLE:
      return { title: `Cannot compare “${tagOf(image)}”`, text: check.reason, unknown: true, remedy: 'tag' }
    case VersionState.LOCAL:
      return { title: 'Built on this node', text: 'No registry has newer versions of it.' }
    case VersionState.NEW:
      return { title: 'Not checked yet', text: '' }
    default:
      // For a database, it is only the newest one with its first number.
      return { title: `You have the newest ${check.otherData ? (/\d+/.exec(tagOf(image))?.[0] ?? '') : ''}`.trim(), text: sentences(check.otherData, checkedAt(check)), remedy: movable }
  }
}

/** Returns the tag of an image, or the beginning of its digest if it has none. */
function tagOf(image: string) {
  const [name = '', digest = ''] = image.split('@')
  return name.slice(name.lastIndexOf('/') + 1).split(':')[1] ?? digest.slice(0, 'sha256:'.length + 12)
}
