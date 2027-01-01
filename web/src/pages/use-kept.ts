import { api, Topic, useCall } from '../api'

/** What somebody has removed, and what can still come back. */
export const useKept = () =>
  useCall(['kept'], (signal) => api.listKept({}, { signal }), {
    topics: [Topic.NODE, Topic.DOCKER, Topic.WORKLOADS, Topic.FILES, Topic.SECRETS, Topic.PEOPLE, Topic.BACKUPS],
  })
