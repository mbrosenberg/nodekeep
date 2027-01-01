import { useQuery } from '@tanstack/react-query'
import { api } from '../api'

/**
 * How much is in the volumes, or in the volumes and folders of an app. The node reads all folders to find
 * out, so this comes later than the rest, and again only after a while.
 */
export const useVolumeSizes = (app = '') => useQuery({ queryKey: ['volume-sizes', app], queryFn: ({ signal }) => api.getVolumeSizes({ app }, { signal }), staleTime: Infinity, gcTime: 300_000 })
