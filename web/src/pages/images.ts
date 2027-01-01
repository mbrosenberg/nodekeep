import { type Image, type ImageGroup, ImageRole } from '../gen/nodekeep/v1/docker_pb'
import { exactBytes, listOf, nearDay } from '../ui/format'

/** The roles of images by their word in the address, in the order of the choice, with what they mean. */
export const roles = {
  'in-use': { title: 'In use', role: ImageRole.IN_USE, meaning: 'A container uses it. It stays.' },
  'one-back': { title: 'One back', role: ImageRole.ONE_BACK, meaning: 'The version before, so that Undo needs no download. It stays.' },
  old: { title: 'Old version', role: ImageRole.OLD, meaning: 'Older than that. It goes.' },
  unused: { title: 'Not used', role: ImageRole.UNUSED, meaning: 'It belongs to nothing. It goes.' },
  'built-here': { title: 'Built here', role: ImageRole.BUILT_HERE, meaning: 'No registry has it. It stays until you remove it.' },
} as const

export type RoleName = keyof typeof roles

export const isRole = (value: unknown): value is RoleName => typeof value === 'string' && value in roles

export const roleTitle = ({ role }: Pick<Image, 'role'>) => Object.values(roles).find((one) => one.role === role)?.title ?? ''

/** Whether a clean-up takes it. */
export const goes = ({ role }: Pick<Image, 'role'>) => role === ImageRole.OLD || role === ImageRole.UNUSED

export interface Images {
  key: string
  title: string
  group: ImageGroup
  images: Image[]
}

const keyOf = (owner: string, builtHere: boolean) => `${builtHere} ${owner}`

/** Images with what they belong to, in the order of the node. What belongs to nothing is at the end, and what was built here after it. */
export function groupsOf(groups: ImageGroup[], images: Image[]): Images[] {
  const placeOf = ({ owner, builtHere }: ImageGroup) => (builtHere ? 2 : owner === '' ? 1 : 0)
  return groups
    .map((group) => ({
      key: keyOf(group.owner, group.builtHere),
      title: group.builtHere ? 'Built here' : group.owner || 'Belongs to nothing',
      group,
      images: images.filter((image) => keyOf(image.owner, image.role === ImageRole.BUILT_HERE) === keyOf(group.owner, group.builtHere)).toSorted(newestFirst),
    }))
    .filter(({ images }) => images.length > 0)
    .toSorted((a, b) => placeOf(a.group) - placeOf(b.group))
}

const repositoryOf = ({ title }: Image) => title.replace(/(@|:[^/]*$).*/, '')
const time = (image: Image) => Number(image.createTime?.seconds ?? 0n)

/** The versions of the same image stand next to each other, with the newest first. What is in use comes before all of them. */
const rank = ({ role }: Image) => (role === ImageRole.IN_USE ? 0 : role === ImageRole.ONE_BACK ? 1 : 2)
const newestFirst = (a: Image, b: Image) => repositoryOf(a).localeCompare(repositoryOf(b)) || rank(a) - rank(b) || time(b) - time(a)

/** Says why an image stays, or what its removal means. */
export function meaningOf(image: Image): string {
  const size = exactBytes(image.sizeBytes, 2)
  const apps = listOf(image.keptFor)
  switch (image.role) {
    case ImageRole.IN_USE:
      return image.containers.length > 0 ? 'It is in use, so it stays.' : `${apps || 'An app'} needs it to start, so it stays.`
    case ImageRole.ONE_BACK:
      if (!apps) return 'Nodekeep goes back to it if an update fails, so it stays.'
      return image.keepUntil ? `Undo can bring back ${apps} until ${nearDay(image.keepUntil)}, so it stays.` : `Undo of ${apps} needs it, so it stays.`
    case ImageRole.OLD:
      if (image.patched) return 'Nodekeep has made it with newer packages. Nobody can download it again, but only the one without them.'
      return `Restore of an older version of ${image.owner} would download it again, ${size}.`
    case ImageRole.BUILT_HERE:
      return 'It was built on this node. No registry has it, so nobody can download it again.'
    default:
      return 'Nothing on this node needs it.'
  }
}
