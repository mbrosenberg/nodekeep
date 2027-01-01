import { useQuery } from '@tanstack/react-query'
import { api, Topic, useCall } from '../api'
import { FileOrder } from '../gen/nodekeep/v1/file_pb'
import { type At, toPath } from './file-path'

/** What the list of the places depends on: a new app or disk is a new place. */
export const useFilePlaces = () => useCall(['file-places'], (signal) => api.listFilePlaces({}, { signal }), { topics: [Topic.WORKLOADS, Topic.DOCKER, Topic.NODE] })

/** The order of the files by the word for it in the address. By name is the usual one. */
export const orders = {
  largest: { title: 'Largest first', order: FileOrder.SIZE, descending: true },
  smallest: { title: 'Smallest first', order: FileOrder.SIZE, descending: false },
  newest: { title: 'Newest first', order: FileOrder.TIME, descending: true },
  oldest: { title: 'Oldest first', order: FileOrder.TIME, descending: false },
  z: { title: 'Name, from the end', order: FileOrder.NAME, descending: true },
}

export type Order = keyof typeof orders

/** The apps change their files without saying so. */
export const useFiles = (at: At | undefined, order: Order | undefined, search: string, limit: number) =>
  useCall(
    ['files', at?.volume, at?.folder, at?.path, order, search, limit],
    (signal) => api.listFiles({ folder: toPath(at ?? {}), order: FileOrder.NAME, ...(order && { order: orders[order].order, descending: orders[order].descending }), search, limit }, { signal }),
    { topics: [Topic.FILES, Topic.WORKLOADS], every: 60, enabled: at !== undefined, keep: true },
  )

/** The node looks at all files in the folders to find out, so their sizes come later than the rest. */
export const useFolderSizes = (at: At, names: string[]) =>
  useQuery({
    queryKey: ['folder-sizes', at.volume, at.folder, at.path, names],
    queryFn: ({ signal }) => api.getFolderSizes({ folder: toPath(at), names }, { signal }),
    enabled: names.length > 0,
    staleTime: 60_000,
    refetchInterval: ({ state }) => state.data?.counting && 1000,
    // The sizes that are known stay while somebody adds or removes one of the folders.
    placeholderData: (before, query) => (query?.queryKey[1] === at.volume && query?.queryKey[2] === at.folder && query?.queryKey[3] === at.path ? before : undefined),
  })
