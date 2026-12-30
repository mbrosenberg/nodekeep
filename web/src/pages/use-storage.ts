import { api, Topic, useCall } from '../api'

/** The disks of the node, what uses them, and what nobody needs any more. */
export const useStorage = (enabled = true) => useCall(['storage'], (signal) => api.getStorage({}, { signal }), { topics: [Topic.NODE, Topic.DOCKER], enabled })
