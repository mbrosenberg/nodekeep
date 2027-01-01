import { api, useCall } from '../api'

/** What containers have used together in the last days, or the node without any. Without days, it is the last one. */
export const useSamples = (containers?: string[], days?: number) => useCall(['samples', containers, days], (signal) => api.listSamples({ containers, days }, { signal }), { every: 60 })
