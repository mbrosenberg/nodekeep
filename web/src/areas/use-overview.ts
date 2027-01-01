import { api, Topic, useCall } from '../api'

/** Everything that an area can depend on. The node looks again only at the areas that it concerns. */
const topics = [Topic.RUNS, Topic.WORKLOADS, Topic.SECRETS, Topic.DOCKER, Topic.SECURITY, Topic.HARDENING, Topic.NETWORK, Topic.PEOPLE, Topic.FIREWALL, Topic.NODE, Topic.BACKUPS, Topic.AUTOMATION, Topic.SETTINGS]

/** How each area is now. The menu, the tabs, and the overview share the answer. */
export const useOverview = () => useCall(['overview'], (signal) => api.getOverview({}, { signal }), { topics, every: 60 })
