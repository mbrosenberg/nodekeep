import { api, Topic, useCall } from '../api'

/** What the images and volumes depend on. */
export const dockerTopics = [Topic.DOCKER, Topic.WORKLOADS]

export const useImages = (enabled = true) => useCall(['images'], (signal) => api.listImages({}, { signal }), { topics: dockerTopics, enabled })
export const useVolumes = (enabled = true) => useCall(['volumes'], (signal) => api.listVolumes({}, { signal }), { topics: dockerTopics, enabled })
