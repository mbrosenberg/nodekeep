import { useQuery } from '@tanstack/react-query'
import { api, Topic, useCall } from '../api'

/** Which data can go to another disk, and where to. */
export const useMoveOptions = (enabled = true) => useCall(['move-options'], (signal) => api.getMoveOptions({}, { signal }), { topics: [Topic.NODE, Topic.DOCKER, Topic.WORKLOADS], enabled })

/** How much the data at these paths is. The node looks at all files to find out, so this comes later than the rest, and again only after a while. */
export const useMoveSizes = (paths: string[]) => useQuery({ queryKey: ['move-sizes', paths], queryFn: ({ signal }) => api.getMoveSizes({}, { signal }), staleTime: Infinity, gcTime: 300_000 })
