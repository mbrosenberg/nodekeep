import { Code, ConnectError, createClient } from '@connectrpc/connect'
import { createConnectTransport } from '@connectrpc/connect-web'
import type { MessageInitShape } from '@bufbuild/protobuf'
import { QueryCache, QueryClient, useQuery } from '@tanstack/react-query'
import { useEffect } from 'react'
import type { ChangeSchema } from './gen/nodekeep/v1/change_pb'
import { Topic } from './gen/nodekeep/v1/change_pb'
import { NodekeepService } from './gen/nodekeep/v1/service_pb'

export const api = createClient(NodekeepService, createConnectTransport({ baseUrl: '/api' }))

/** One thing to change on the node, as the contract describes it. */
export type Change = NonNullable<MessageInitShape<typeof ChangeSchema>['change']>

export const queries: QueryClient = new QueryClient({
  queryCache: new QueryCache({
    onError: (error, query) => {
      // The session has ended while the page was open. Asking for it leads to the sign-in.
      if (isSignedOut(error) && query.queryKey[0] !== 'session') void queries.invalidateQueries({ queryKey: ['session'] })
    },
  }),
  defaultOptions: {
    queries: {
      // Events tell when data has changed.
      staleTime: 60_000,
      retry: (count, error) => count < 3 && ConnectError.from(error).code === Code.Unavailable,
    },
  },
})

interface CallOptions {
  /** The data to load again when one of these topics changes. */
  topics?: Topic[]
  /** How often to load the data anyway, in seconds. */
  every?: number
  enabled?: boolean
}

/** Loads data, and keeps it current. The key names the call and its arguments. */
export function useCall<T>(key: unknown[], call: (signal: AbortSignal) => Promise<T>, options: CallOptions = {}) {
  return useQuery({
    queryKey: key,
    queryFn: ({ signal }) => call(signal),
    enabled: options.enabled ?? true,
    refetchInterval: options.every ? options.every * 1000 : false,
    meta: { topics: options.topics ?? [] },
  })
}

/** Loads all data again that depends on one of the topics. */
export function refresh(topics: Topic[]) {
  void queries.invalidateQueries({
    predicate: (query) => (query.meta?.topics as Topic[] | undefined)?.some((topic) => topics.includes(topic)) ?? false,
  })
}

/**
 * Calls once again and again until the signal ends it, each time with a new connection.
 * once returns whether it has got anything. After several times without, it waits longer.
 */
export async function follow(signal: AbortSignal, once: () => Promise<boolean>) {
  let wait = 1
  while (!signal.aborted) {
    wait = (await once()) ? 1 : Math.min(wait * 2, 30)
    await new Promise((done) => setTimeout(done, wait * 1000))
  }
}

/** Follows the events of the node for as long as the page is open. */
export function useEvents() {
  useEffect(() => {
    const abort = new AbortController()
    let missed = false
    void follow(abort.signal, async () => {
      let heard = false
      try {
        for await (const event of api.watchEvents({}, { signal: abort.signal })) {
          if (missed) void queries.invalidateQueries()
          missed = false
          heard = true
          refresh(event.topics)
        }
      } catch {
        // Try again.
      }
      // Nobody tells what happens while there is no connection.
      missed = true
      return heard
    })
    return () => abort.abort()
  }, [])
}

export function messageOf(error: unknown): string {
  const { rawMessage } = ConnectError.from(error)
  const text = rawMessage || 'Nodekeep does not answer'
  const sentence = text.charAt(0).toUpperCase() + text.slice(1)
  return /[.!?]$/.test(sentence) ? sentence : `${sentence}.`
}

export function isSignedOut(error: unknown): boolean {
  return error !== null && ConnectError.from(error).code === Code.Unauthenticated
}

export { Topic }
