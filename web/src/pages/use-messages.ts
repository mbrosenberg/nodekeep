import { api, Topic, useCall } from '../api'
import type { MessageSettings } from '../gen/nodekeep/v1/message_pb'

/** Where messages go, and about what. */
export const useMessages = () => useCall(['messages'], (signal) => api.getMessages({}, { signal }), { topics: [Topic.SETTINGS] })

/** Whether Nodekeep sends messages at all. */
export const goesAnywhere = (settings: MessageSettings) => Boolean(settings.pushAddress || settings.emailTo)
