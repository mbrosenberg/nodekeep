import { api, Topic, useCall } from '../api'

/** How busy the node is. */
export const useLoad = (options: { every: number; enabled?: boolean }) => useCall(['load'], (signal) => api.getLoad({}, { signal }), { topics: [Topic.NODE, Topic.DOCKER], ...options })
