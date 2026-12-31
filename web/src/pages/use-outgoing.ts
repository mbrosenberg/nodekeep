import { api, Topic, useCall } from '../api'

/** What an app may connect to, and where it has connected to. */
export const useOutgoing = (app: string) => useCall(['outgoing', app], (signal) => api.getOutgoing({ app }, { signal }), { topics: [Topic.FIREWALL, Topic.WORKLOADS], every: 60 })
