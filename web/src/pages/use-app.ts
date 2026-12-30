import { api, Topic, useCall } from '../api'

/** One of the apps. Without a name, it waits for one. */
export const useApp = (name: string) =>
  useCall(
    ['app', name],
    async (signal) => {
      const { app } = await api.getApp({ name }, { signal })
      if (!app) throw new Error('There is no such app')
      return app
    },
    { topics: [Topic.WORKLOADS], enabled: name !== '' },
  )
