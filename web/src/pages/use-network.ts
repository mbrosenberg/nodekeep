import { api, Topic, useCall } from '../api'

/** The domain, the addresses, and the names at home. */
export const useNetwork = (enabled = true) => useCall(['network'], (signal) => api.getNetwork({}, { signal }), { topics: [Topic.NETWORK, Topic.WORKLOADS], every: 60, enabled })
