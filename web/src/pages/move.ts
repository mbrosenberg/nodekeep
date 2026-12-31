import type { MovableApp, MovablePart, MoveTarget } from '../gen/nodekeep/v1/node_pb'
import { bytes, sum } from '../ui/format'

/** How long an app needs in any case to stop, to start, and to look at all files. */
const least = 60_000

/** How much each part is by its path. It is absent while the node still looks at the files. */
export type Sizes = Record<string, bigint> | undefined

/** Something that moves. Without a size, nobody knows how much it is. */
type Part = Pick<MovablePart, 'disk' | 'database'> & { size: number | undefined }

export const sizeOf = (parts: Part[]) => (parts.some(({ size }) => size === undefined) ? undefined : sum(parts.map(({ size }) => size ?? 0)))

/** The parts of the chosen apps that are not on the disk yet. Without a disk, that is all of them. */
export const moving = (apps: MovableApp[], sizes: Sizes, target?: string): Part[] =>
  apps
    .flatMap((app) => app.parts)
    .filter(({ disk }) => target === undefined || disk !== target)
    .map(({ disk, database, path }) => ({ disk, database, size: sizes && path in sizes ? Number(sizes[path]) : undefined }))

/** Returns for example "274 GB of files, 2.9 GB of database". */
export function contentOf(parts: Part[]): string | undefined {
  const files = sizeOf(parts.filter((part) => !part.database))
  const database = sizeOf(parts.filter((part) => part.database))
  if (files === undefined || database === undefined) return undefined
  return [(files > 0 || database === 0) && `${bytes(files)} of files`, database > 0 && `${bytes(database)} of database`].filter(Boolean).join(', ')
}

/** Milliseconds that a disk needs for its parts. The slower one of the two disks counts. */
function took(parts: Part[], targets: MoveTarget[], target: MoveTarget) {
  const speed = (disk: string) => Number(targets.find(({ name }) => name === disk)?.bytesPerSecond ?? target.bytesPerSecond)
  return sum(parts.map((part) => ((part.size ?? 0) / Math.max(1, Math.min(speed(part.disk), Number(target.bytesPerSecond)))) * 1000))
}

export interface Times {
  backup: number
  copy: number
  rest: number
  compare: number
}

/**
 * About how long each step takes, in milliseconds. unsaved are the apps without any backup. For the
 * others, the next one only needs what is new. A database changes all the time, so all of it is copied
 * again once the app has stopped.
 */
export function timesOf(apps: MovableApp[], sizes: Sizes, targets: MoveTarget[], target: MoveTarget, unsaved: MovableApp[]): Times | undefined {
  const parts = moving(apps, sizes, target.name)
  if (sizeOf(parts) === undefined) return undefined
  const databases = took(parts.filter((part) => part.database), targets, target)
  return { backup: least + took(moving(unsaved, sizes), targets, target), copy: took(parts, targets, target), rest: least + databases, compare: least + databases }
}

/** Returns for example "3 h 10 min". Nobody knows it to the second. */
export function about(milliseconds: number): string {
  const minutes = Math.max(1, Math.round(milliseconds / 60_000))
  if (minutes < 60) return `${minutes} min`
  const rounded = Math.round(minutes / 10) * 10
  return `${Math.floor(rounded / 60)} h${rounded % 60 > 0 ? ` ${rounded % 60} min` : ''}`
}

const names = new Intl.ListFormat('en-GB')

/** Returns for example "Films, Photos and Wiki". */
export const list = (titles: string[]) => names.format(titles)
