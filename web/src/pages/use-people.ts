import { api, Topic, useCall } from '../api'

/** Everyone who has an account, and the groups with what they open. */
export const usePeople = (enabled = true) => useCall(['people'], (signal) => api.listPeople({}, { signal }), { topics: [Topic.PEOPLE, Topic.NETWORK], enabled })

/** The groups alone, for their titles. It is much less work for the node. */
export const useGroups = (enabled = true) => useCall(['groups'], (signal) => api.listGroups({}, { signal }), { topics: [Topic.PEOPLE], enabled })
