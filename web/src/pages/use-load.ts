import { api, Topic, useCall } from '../api'

/** How busy the node is. */
export const useLoad = (options: { every: number; enabled?: boolean }) => useCall(['load'], (signal) => api.getLoad({}, { signal }), { topics: [Topic.NODE, Topic.DOCKER], ...options })

/** How much of something is used, from 0 to 1. */
export const partOf = (used: bigint, total: bigint) => (total > 0n ? Number(used) / Number(total) : 0)
