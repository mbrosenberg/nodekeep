import { api, Topic, useCall } from '../api'

/** The computer itself: its name, its network, and who may sign in there. */
export const useNode = () => useCall(['node'], (signal) => api.getNode({}, { signal }), { topics: [Topic.NODE, Topic.SECURITY, Topic.HARDENING] })
