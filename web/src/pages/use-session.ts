import { api, Topic, useCall } from '../api'

/** Who is signed in, and what the frame of each page shows. */
export const useSession = () => useCall(['session'], (signal) => api.getSession({}, { signal }), { topics: [Topic.RUNS, Topic.NODE, Topic.SETTINGS] })
