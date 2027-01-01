import { api, Topic, useCall } from '../api'

/** The computer itself: its name, its network, and who may sign in there. */
export const useNode = (every?: number) => useCall(['node'], (signal) => api.getNode({}, { signal }), { topics: [Topic.NODE, Topic.SECURITY, Topic.HARDENING], every })

/** The services of the node. */
export const useServices = (enabled = true) => useCall(['services'], (signal) => api.listServices({}, { signal }), { topics: [Topic.NODE], every: 30, enabled })
