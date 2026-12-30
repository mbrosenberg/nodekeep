import { api, Topic, useCall } from '../api'
import type { Container, ListWorkloadsResponse } from '../gen/nodekeep/v1/workload_pb'

interface Options {
  /** Also loads how much each container uses, which takes the node longer. */
  usage?: boolean
  enabled?: boolean
}

/** All apps and services with their containers, always current. */
export const useWorkloads = ({ usage = false, enabled }: Options = {}) =>
  useCall(['workloads', usage], (signal) => api.listWorkloads({ usage }, { signal }), { topics: [Topic.WORKLOADS], every: 15, enabled })

export const allContainers = ({ platform, apps, unmanaged }: ListWorkloadsResponse): Container[] =>
  [...platform, ...apps].flatMap((workload) => workload.containers).concat(unmanaged)
