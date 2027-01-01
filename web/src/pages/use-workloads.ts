import { api, Topic, useCall } from '../api'

interface Options {
  /** Also loads how much each container uses, which takes the node longer. */
  usage?: boolean
  enabled?: boolean
}

/** All apps and services with their containers, always current. */
export const useWorkloads = ({ usage = false, enabled }: Options = {}) =>
  useCall(['workloads', usage], (signal) => api.listWorkloads({ usage }, { signal }), { topics: [Topic.WORKLOADS], every: 15, enabled })
