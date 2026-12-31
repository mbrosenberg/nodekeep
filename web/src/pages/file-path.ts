import type { FilePath } from '../gen/nodekeep/v1/file_pb'

/** A file or a folder as the address of the page has it. */
export interface At {
  volume?: string
  folder?: string
  path?: string
}

export const toAt = ({ volume, folder, path }: Pick<FilePath, 'volume' | 'folder' | 'path'>): At => ({ volume: volume || undefined, folder: folder || undefined, path: path || undefined })

export const toPath = ({ volume = '', folder = '', path = '' }: At) => ({ volume, folder, path })

export const isSamePlace = (one: At, other: At) => one.volume === other.volume && one.folder === other.folder

export const isSame = (one: At, other: At) => isSamePlace(one, other) && (one.path ?? '') === (other.path ?? '')

export const join = (folder: string | undefined, name: string) => (folder ? `${folder}/${name}` : name)

export const parentOf = (path: string) => path.split('/').slice(0, -1).join('/')

/** Each folder of a path, with the path that leads to it. */
export const stepsTo = (path = '') => path.split('/').filter(Boolean).map((title, index, all) => ({ title, path: all.slice(0, index + 1).join('/') }))
