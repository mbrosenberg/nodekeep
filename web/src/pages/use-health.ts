import { api, Topic, useCall } from '../api'

/** What is wrong with the node itself now. */
export const useHealth = () => useCall(['health'], (signal) => api.getHealth({}, { signal }), { topics: [Topic.NODE, Topic.DOCKER], every: 60 })
