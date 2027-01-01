import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { type ScanTarget, VersionState } from '../gen/nodekeep/v1/security_pb'
import { dayOf, when } from '../ui/format'
import type { MarkKind } from '../ui/mark'
import { newVersionOf } from './patches'

/** What somebody can do to know the newest version, or to get it. */
export type Remedy = 'token' | 'tag' | 'database'

export interface NewestVersion {
  title: string
  /** What there is to say besides. */
  text: string
  mark: MarkKind
  remedy?: Remedy
}

/** Returns for example "28 December", or "today 03:40". */
function since(at: Timestamp) {
  const day = dayOf(at)
  return /\d/.test(day) ? day : when(at)
}

/** Puts sentences next to each other, of which some are empty. A single one stays as it is. */
function sentences(...parts: string[]) {
  const all = parts.filter(Boolean)
  return all.length > 1 ? all.map((part) => part.replace(/\.?$/, '.')).join(' ') : (all[0] ?? '')
}

interface BriefOptions {
  /** Leaves out when that was. */
  brief?: boolean
  /** The next version of a database, such as "PostgreSQL 19", if its page says what to think of before. Its name is enough then. */
  newer?: string
}

/** Says what Nodekeep knows about the newest version of the image of an app or a service. It is nothing for an image without a check. */
export function newestVersionOf({ image, update, versionCheck: check }: ScanTarget, workload: string, { brief, newer }: BriefOptions = {}): NewestVersion | undefined {
  if (!check) return
  if (check.state === VersionState.UNCHECKED) {
    const last = check.checkTime ?? check.failTime
    // An answer from before can still be the way to a newer version.
    return { title: `Not checked${last ? ` since ${since(last)}` : ''}`, text: sentences(update ? newVersionOf(update) : '', check.reason), mark: update?.doubt ? 'wrong' : 'look', remedy: check.token ? 'token' : undefined }
  }
  const offer = check.databaseOffers.find(({ app }) => app === workload)
  const otherData = newer ? '' : (offer?.text ?? check.otherData)
  const checked = check.checkTime && !brief ? `Checked ${when(check.checkTime)}` : ''
  const incomparable = check.state === VersionState.INCOMPARABLE
  // Its Update means this version. The way to another major one comes after that.
  if (update) return { title: newVersionOf(update), text: incomparable ? check.reason : sentences(checked, otherData), mark: update.doubt ? 'wrong' : 'better', remedy: incomparable ? 'tag' : undefined }
  switch (check.state) {
    case VersionState.INCOMPARABLE:
      return { title: `Cannot compare “${tagOf(image)}”`, text: check.reason, mark: 'look', remedy: 'tag' }
    case VersionState.LOCAL:
      return { title: 'Built on this node', text: 'No registry has newer versions of it.', mark: 'none' }
    case VersionState.NEW:
      return { title: 'Not checked yet', text: '', mark: 'none' }
    default:
      if (newer) return { title: `${newer} is there`, text: '', mark: 'better' }
      if (brief && !otherData) return { title: 'The newest', text: '', mark: 'good' }
      // For a database, it is only the newest one with its first number.
      return { title: `You have the newest ${otherData ? (/\d+/.exec(tagOf(image))?.[0] ?? '') : ''}`.trim(), text: sentences(otherData, checked), mark: 'good', remedy: offer && 'database' }
  }
}

/** Returns where an image comes from, without its tag and its digest. */
export const repositoryOf = (image: string) => image.replace(/@.*$/, '').replace(/:[^/:]*$/, '')

/** Returns the tag of an image, or the beginning of its digest if it has none. */
export function tagOf(image: string) {
  const [name = '', digest = ''] = image.split('@')
  return name.slice(name.lastIndexOf('/') + 1).split(':')[1] ?? digest.slice(0, 'sha256:'.length + 12)
}
