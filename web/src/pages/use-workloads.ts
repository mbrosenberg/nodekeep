import { api, Topic, useCall } from '../api'

/** All apps and services with their containers, always current. */
export const useWorkloads = (enabled = true) => useCall(['workloads'], (signal) => api.listWorkloads({}, { signal }), { topics: [Topic.WORKLOADS], every: 15, enabled })
