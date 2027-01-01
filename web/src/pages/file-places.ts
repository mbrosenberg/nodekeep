import type { FileApp, FileUser, ListFilePlacesResponse } from '../gen/nodekeep/v1/file_pb'
import { listOf } from '../ui/format'
import type { Step } from '../ui/parts'
import { shortName } from './docker-names'
import { type At, isSame, isSamePlace, stepsTo, toAt } from './file-path'

type Places = Pick<ListFilePlacesResponse, 'disks' | 'apps'>

/** Where the files of an app are. Only an app with several places has a page with all of them. */
export const placeOfApp = ({ name, places }: FileApp): At & { app?: string } => {
  const [first, second] = places
  return first?.path && !second ? toAt(first.path) : { app: name }
}

export const diskOf = (places: Places | undefined, at: At) => places?.disks.find(({ path }) => path && isSamePlace(toAt(path), at))

/** The app that has a place. A folder on a disk belongs to the disk. */
export const appOf = (places: Places | undefined, at: At) => (diskOf(places, at) ? undefined : places?.apps.find((app) => app.places.some(({ path }) => path && isSamePlace(toAt(path), at))))

/** What leads to a folder, with the folder itself at the end. */
export function stepsOf(places: Places | undefined, at: At): Step[] {
  const step = (title: string, search: At & { app?: string }): Step => ({ title, link: { to: '/storage/files', search } })
  const top = { volume: at.volume, folder: at.folder }
  const app = appOf(places, at)
  const title = diskOf(places, at)?.title ?? app?.places.find(({ path }) => path && isSame(toAt(path), top))?.title ?? shortName(at.volume ?? at.folder ?? '')
  const start = !app ? [step(title, top)] : app.places.length > 1 ? [step(app.title, { app: app.name }), step(title, top)] : [step(app.title, top)]
  return [...start, ...stepsTo(at.path).map(({ title, path }) => step(title, { ...top, path }))]
}

/** Says who else uses a folder, such as "Films reads this folder". own is the app whose folder it is. */
export function usersText(users: Pick<FileUser, 'title' | 'reads'>[], own?: string): string {
  const others = users.filter(({ title }) => title !== own)
  if (others.length === 0) return ''
  const verb = others.every(({ reads }) => reads) ? 'read' : 'use'
  return `${listOf(others.map(({ title }) => title))} ${others.length === 1 ? `${verb}s` : verb} this folder`
}
