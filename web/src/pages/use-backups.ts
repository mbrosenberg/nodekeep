import { api, Topic, useCall } from '../api'

/** Where the backups go, and which there are. */
export const useBackups = () => useCall(['backups'], (signal) => api.getBackups({}, { signal }), { topics: [Topic.BACKUPS, Topic.WORKLOADS] })
