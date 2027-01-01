import { api, Topic, useCall } from '../api'

/** All secrets, without their values. */
export const useSecrets = (enabled = true) => useCall(['secrets'], (signal) => api.listSecrets({}, { signal }), { topics: [Topic.SECRETS, Topic.WORKLOADS], enabled })

/** One secret with its versions, and who gets it. */
export const useSecret = (path: string, name: string) => useCall(['secret', path, name], (signal) => api.getSecret({ path, name }, { signal }), { topics: [Topic.SECRETS, Topic.WORKLOADS] })
