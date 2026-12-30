import { api, Topic, useCall } from '../api'

/** Who is signed in, and what the frame of each page shows. */
export const useSession = () => useCall(['session'], (signal) => api.getSession({}, { signal }), { topics: [Topic.RUNS, Topic.NODE] })

/** The version of Nodekeep, and a newer one. */
export const useRelease = () => useCall(['release'], (signal) => api.getRelease({}, { signal }), { topics: [Topic.SETTINGS] })
