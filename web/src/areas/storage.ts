import { type DiskMount, type HealthProblem, HealthProblemKind as Kind } from '../gen/nodekeep/v1/node_pb'
import { bytes } from '../ui/format'
import { type Action, type Area, mono, type Sentence, type State, strong } from './area'

const show: Action = { word: 'Show', subject: 'the disks', link: { to: '/storage' } }

const partOf = ({ usedBytes, totalBytes }: DiskMount) => Number(usedBytes) / Number(totalBytes || 1n)
/** Says how much of a disk is used. */
export const percentOf = (mount: DiskMount) => `${Math.round(partOf(mount) * 100)} %`

/** What a disk is called. That of Debian needs no name. */
const diskOf = ({ path }: DiskMount): Sentence => (path === '/' ? ['The disk'] : ['The disk at ', mono(path)])

/** Says how full it is, and how much space there is to win. removable is absent if nobody knows that. */
function full(mount: DiskMount, removable?: bigint): State {
  const helps = mount.path === '/' && removable !== 0n
  const value = partOf(mount)
  return {
    level: 'look',
    alone: true,
    sentence: [...diskOf(mount), ' is ', { text: percentOf(mount), look: 'orange' }, ' full.', ...(helps && removable ? [' Clean up frees ', strong(bytes(removable)), ' that nobody needs.'] : [])],
    action: helps ? { word: 'Clean up', subject: 'the node', change: { case: 'cleanUp', value: {} } } : show,
    meter: { label: 'Used', value, after: helps && removable ? Math.max(0, value - Number(removable) / Number(mount.totalBytes)) : undefined, color: 'orange' },
  }
}

export const storage: Area = {
  title: 'Storage',
  icon: 'drum',
  link: { to: '/storage' },
  tabs: [
    { title: 'Disks', link: { to: '/storage' } },
    { title: 'Files', link: { to: '/storage/files' } },
    { title: 'Images', link: { to: '/storage/images' } },
    { title: 'Volumes', link: { to: '/storage/volumes' } },
  ],
  look: ({ storage, backups }) => {
    if (!storage) return
    const { mounts, problems, removableBytes } = storage
    const [fullest] = mounts.toSorted((a, b) => partOf(b) - partOf(a))
    // Somebody can free space on the disk of Debian at once, so it comes before the other full ones.
    const isOther = ({ kind, subjects }: HealthProblem) => kind === Kind.DISK_FULL && !subjects.includes('/')
    const ordered = [...problems.filter((problem) => !isOther(problem)), ...problems.filter(isOther)]
    return {
      sentence: fullest ? [...diskOf(fullest), ` is ${percentOf(fullest)} full.`] : [],
      more: mounts.length > 1 ? [`It is the fullest of ${mounts.length}.`] : [],
      states: ordered.map((problem): State => {
        const { kind, title, text, subjects } = problem
        if (kind === Kind.DISK_FULL) {
          const mount = mounts.find(({ path }) => subjects.includes(path))
          return mount ? full(mount, removableBytes) : { level: 'look', alone: true, sentence: [strong(title), '.'], action: show }
        }
        const state = { level: kind === Kind.DISK_WEAK ? 'look' : 'wrong', alone: true, sentence: [strong(title), `. ${text}`] } as const
        const [disk] = subjects
        if (kind === Kind.DISK_MISSING) return { ...state, action: show }
        if (disk) return { ...state, action: { word: 'Move data', subject: `away from ${disk}`, link: { to: '/storage/move', search: { disk } } } }
        if (kind === Kind.DISK_WEAK) return { ...state, action: show }
        return { ...state, action: backups?.places ? { word: 'Back up', subject: 'everything', change: { case: 'backUp', value: {} } } : { word: 'Add place', subject: 'for backups', link: { to: '/backups/target' } } }
      }),
    }
  },
  owns: (change) => ['cleanUp', 'moveData', 'useDisk'].includes(change),
}
