import { api, Topic, useCall } from '../api'

/** The rules, the open ports, and who was refused. */
export const useFirewall = (enabled = true) => useCall(['firewall'], (signal) => api.getFirewall({}, { signal }), { topics: [Topic.FIREWALL, Topic.NETWORK, Topic.WORKLOADS], every: 60, enabled })
