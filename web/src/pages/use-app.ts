import { Code, ConnectError } from '@connectrpc/connect'
import { api, Topic, useCall } from '../api'

/** One of the apps. Without a name, it waits for one. */
export const useApp = (name: string) =>
  useCall(
    ['app', name],
    async (signal) => {
      const { app } = await api.getApp({ name }, { signal })
      if (!app) throw new ConnectError('There is no such app', Code.NotFound)
      return app
    },
    { topics: [Topic.WORKLOADS, Topic.SECURITY, Topic.BACKUPS], enabled: name !== '' },
  )
