import { api, Topic, useCall } from '../api'

/** The versions of an app, the newest first. The first one runs. */
export const useAppVersions = (name: string) => useCall(['app-versions', name], (signal) => api.listAppVersions({ name }, { signal }), { topics: [Topic.WORKLOADS] })
