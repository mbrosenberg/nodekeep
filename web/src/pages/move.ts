import type { MovableApp, MovablePart, MoveTarget } from '../gen/nodekeep/v1/node_pb'
import { bytes, sum } from '../ui/format'

/** How long an app needs in any case to stop, to start, and to look at all files. */
const least = 60_000

/** The files that move. An absent size means that nobody knows it yet. */
export const sizeOf = (parts: MovablePart[]) => (parts.some((part) => part.sizeBytes === undefined) ? undefined : sum(parts.map((part) => Number(part.sizeBytes))))

/** The parts of the chosen apps that are not on the disk yet. Without a disk, that is all of them. */
export const moving = (apps: MovableApp[], target?: string) => apps.flatMap((app) => app.parts).filter((part) => target === undefined || part.disk !== target)

/** Returns for example "274 GB of files, 2.9 GB of database". */
export function contentOf(parts: MovablePart[]): string | undefined {
  const files = sizeOf(parts.filter((part) => !part.database))
  const database = sizeOf(parts.filter((part) => part.database))
  if (files === undefined || database === undefined) return undefined
  return [(files > 0 || database === 0) && `${bytes(files)} of files`, database > 0 && `${bytes(database)} of database`].filter(Boolean).join(', ')
}

/** Milliseconds that a disk needs for its parts. The slower one of the two disks counts. */
function took(parts: MovablePart[], targets: MoveTarget[], target: MoveTarget) {
  const speed = (disk: string) => Number(targets.find(({ name }) => name === disk)?.bytesPerSecond ?? target.bytesPerSecond)
  return sum(parts.map((part) => (Number(part.sizeBytes ?? 0n) / Math.max(1, Math.min(speed(part.disk), Number(target.bytesPerSecond)))) * 1000))
}

export interface Times {
  backup: number
  copy: number
  rest: number
  compare: number
}

/**
 * About how long each step takes, in milliseconds. saved are the names of the apps that have a
 * backup, which only needs what is new. A database changes all the time, so all of it is copied
 * again once the app has stopped.
 */
export function timesOf(apps: MovableApp[], targets: MoveTarget[], target: MoveTarget, saved: string[]): Times | undefined {
  const parts = moving(apps, target.name)
  if (sizeOf(parts) === undefined) return undefined
  const databases = took(parts.filter((part) => part.database), targets, target)
  const unsaved = took(moving(apps.filter((app) => !saved.includes(app.name))), targets, target)
  return { backup: least + unsaved, copy: took(parts, targets, target), rest: least + databases, compare: least + databases }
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
