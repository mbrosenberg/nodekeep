import { api, Topic, useCall } from '../api'

/** The mail server, and the apps that can send emails through it. */
export const useEmail = () => useCall(['email'], (signal) => api.getEmail({}, { signal }), { topics: [Topic.SETTINGS, Topic.WORKLOADS] })

/** What an app has sent, without the addresses. */
export const useEmails = (app: string) => useCall(['emails', app], (signal) => api.listEmails({ app }, { signal }), { topics: [Topic.SETTINGS] })
