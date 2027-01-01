import { Code, ConnectError } from '@connectrpc/connect'
import { api, Topic, useCall } from '../api'
import type { GetContainerResponse } from '../gen/nodekeep/v1/container_pb'

export type ShownContainer = GetContainerResponse & { container: NonNullable<GetContainerResponse['container']> }

/** All about a container, always current. Without usage, it loads only what changes with the container. */
export const useContainer = (name: string, { usage = true } = {}) =>
  useCall(
    ['container', name],
    async (signal) => {
      const response = await api.getContainer({ name }, { signal })
      if (!response.container) throw new ConnectError('There is no such container', Code.NotFound)
      return response as ShownContainer
    },
    { topics: [Topic.WORKLOADS], every: usage ? 15 : undefined },
  )
