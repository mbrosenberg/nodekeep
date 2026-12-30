import { api, Topic, useCall } from '../api'

/** Where messages go, and about what. */
export const useMessages = () => useCall(['messages'], (signal) => api.getMessages({}, { signal }), { topics: [Topic.SETTINGS] })
