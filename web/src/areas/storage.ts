import { HealthProblemKind as Kind } from '../gen/nodekeep/v1/node_pb'
import type { StorageOverview } from '../gen/nodekeep/v1/overview_pb'
import { bytes } from '../ui/format'
import { type Action, type Area, mono, type Sentence, type State, strong } from './area'

const show: Action = { word: 'Show', subject: 'the disks', link: { to: '/storage' } }

const percentOf = ({ usedBytes, totalBytes }: StorageOverview) => Math.round((Number(usedBytes) / Number(totalBytes || 1n)) * 100)

/** What a full disk is called. That of Debian needs no name. */
const diskOf = (path: string): Sentence => (path === '/' || path === '' ? ['The disk'] : ['The disk at ', mono(path)])

/** Says how full it is, and how much space there is to win. */
function full(storage: StorageOverview): State {
  const { path, usedBytes, totalBytes, removableBytes = 0n } = storage
  const isOfSystem = path === '/' && removableBytes > 0n
  const value = Number(usedBytes) / Number(totalBytes || 1n)
  return {
    level: 'look',
    alone: true,
    sentence: [...diskOf(path), ' is ', { text: `${percentOf(storage)} %`, look: 'orange' }, ' full.', ...(isOfSystem ? [' Clean up frees ', strong(bytes(removableBytes)), ' that nobody needs.'] : [])],
    action: isOfSystem ? { word: 'Clean up', subject: 'the node', change: { case: 'cleanUp', value: {} } } : show,
    meter: { label: 'Used', value, after: isOfSystem ? Math.max(0, value - Number(removableBytes) / Number(totalBytes)) : undefined, color: 'orange' },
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
    const { path, fileSystems, problems } = storage
    return {
      sentence: [...diskOf(path), ` is ${percentOf(storage)} % full.`],
      more: fileSystems > 1 ? [`It is the fullest of ${fileSystems}.`] : [],
      states: problems.map((problem): State => {
        const { kind, title, text, subjects } = problem
        if (kind === Kind.DISK_FULL) return subjects.includes(path) ? full(storage) : { level: 'look', alone: true, sentence: [strong(title), '.'], action: show }
        const state = { level: kind === Kind.DISK_WEAK ? 'look' : 'wrong', alone: true, sentence: [strong(title), `. ${text}`] } as const
        const [disk] = subjects
        if (kind === Kind.DISK_MISSING) return { ...state, action: show }
        if (disk) return { ...state, action: { word: 'Move data', subject: `away from ${disk}`, link: { to: '/storage/move', search: { disk } } } }
        if (kind === Kind.DISK_WEAK) return { ...state, action: show }
        return { ...state, action: backups?.places ? { word: 'Back up', subject: 'everything', change: { case: 'backUp', value: {} } } : { word: 'Add place', subject: 'for backups', link: { to: '/backups' } } }
      }),
    }
  },
  owns: (change) => ['cleanUp', 'moveData', 'useDisk'].includes(change),
}
