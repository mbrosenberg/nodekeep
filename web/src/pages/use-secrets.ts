import { api, Topic, useCall } from '../api'

/** All secrets, without their values. */
export const useSecrets = (enabled = true) => useCall(['secrets'], (signal) => api.listSecrets({}, { signal }), { topics: [Topic.SECRETS, Topic.WORKLOADS], enabled })
