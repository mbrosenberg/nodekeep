import { useQuery } from '@tanstack/react-query'
import { api } from '../api'

/** The node looks at all files to find out, so this comes later than the rest, and again only after a while. */
export const useAppSizes = () => useQuery({ queryKey: ['app-sizes'], queryFn: ({ signal }) => api.getAppSizes({}, { signal }), staleTime: Infinity, gcTime: 300_000 })
