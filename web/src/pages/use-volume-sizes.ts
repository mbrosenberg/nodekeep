import { useQuery } from '@tanstack/react-query'
import { api } from '../api'

/** Docker reads all folders to find out, so this comes later than the rest, and again only after a while. */
export const useVolumeSizes = () => useQuery({ queryKey: ['volume-sizes'], queryFn: ({ signal }) => api.getVolumeSizes({}, { signal }), staleTime: Infinity, gcTime: 300_000 })
