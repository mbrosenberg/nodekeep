import { api, Topic, useCall } from '../api'

/** The domain, the addresses, and the names at home. */
export const useNetwork = () => useCall(['network'], (signal) => api.getNetwork({}, { signal }), { topics: [Topic.NETWORK, Topic.WORKLOADS], every: 60 })
