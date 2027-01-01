import { Code, ConnectError, createClient, type Interceptor } from '@connectrpc/connect'
import { createConnectTransport } from '@connectrpc/connect-web'
import type { MessageInitShape } from '@bufbuild/protobuf'
import { keepPreviousData, QueryCache, QueryClient, useQuery } from '@tanstack/react-query'
import { useEffect } from 'react'
import type { ChangeSchema } from './gen/nodekeep/v1/change_pb'
import { Topic } from './gen/nodekeep/v1/change_pb'
import { NodekeepService } from './gen/nodekeep/v1/service_pb'
import { hearOf } from './runs'

/** How long somebody may do nothing until the page counts as left alone. */
const attention = 60_000
let used = Date.now()
for (const event of ['pointermove', 'pointerdown', 'keydown', 'wheel']) window.addEventListener(event, () => (used = Date.now()), { passive: true })

let loaded: string | undefined
let held = false

/** Says whether the page has to stay as it is, because it does something that would end with it. */
export const holdPage = (hold: boolean) => (held = hold)

/** Tells whether somebody uses the page. */
const attend: Interceptor = (next) => (request) => {
  if (Date.now() - used > attention) request.header.set('Unattended', '1')
  return next(request)
}

/** Loads the page again after an update of Nodekeep. */
const watch: Interceptor = (next) => async (request) => {
  const response = await next(request)
  const version = response.header.get('Nodekeep-Version') ?? undefined
  loaded ??= version
  if (version && version !== loaded && !held) window.location.reload()
  return response
}

const connect = (useBinaryFormat: boolean, ...interceptors: Interceptor[]) => createClient(NodekeepService, createConnectTransport({ baseUrl: '/api', interceptors, useBinaryFormat }))
export const api = connect(false, attend, watch)
/** For whole files, which are a third larger as JSON. */
export const files = connect(true, attend, watch)
/**
 * For files that somebody adds. That can take hours in which nobody touches the page, and the
 * session must not end meanwhile.
 */
export const uploading = connect(true)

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
      // A page that somebody comes back to after a long run is as high as before, and scrolls to the same place.
      gcTime: 3_600_000,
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
  /** Shows what was there for the key before until the new data comes. */
  keep?: boolean
}

/** Loads data, and keeps it current. The key names the call and its arguments. */
export function useCall<T>(key: unknown[], call: (signal: AbortSignal) => Promise<T>, options: CallOptions = {}) {
  return useQuery({
    queryKey: key,
    queryFn: ({ signal }) => call(signal),
    enabled: options.enabled ?? true,
    placeholderData: options.keep ? keepPreviousData : undefined,
    refetchInterval: options.every ? options.every * 1000 : false,
    meta: { topics: options.topics ?? [] },
  })
}

/** Loads all data again that depends on one of the topics. */
function refresh(topics: Topic[]) {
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
    if (signal.aborted) return
    await new Promise((done) => setTimeout(done, wait * 1000))
  }
}

/** Follows the events of the node for as long as the page is open. Only administrators get them. */
export function useEvents(enabled: boolean) {
  useEffect(() => {
    if (!enabled) return
    const abort = new AbortController()
    let missed = false
    void follow(abort.signal, async () => {
      let heard = false
      try {
        for await (const event of api.watchEvents({}, { signal: abort.signal })) {
          if (missed) void queries.invalidateQueries()
          missed = false
          hearOf(event.runs, !heard)
          heard = true
          refresh(event.topics)
        }
      } catch (error) {
        // Somebody can have ended the session. The page then shows the sign-in at once.
        if (isSignedOut(error)) void queries.invalidateQueries({ queryKey: ['session'] })
      }
      // Nobody tells what happens while there is no connection.
      missed = true
      return heard
    })
    return () => abort.abort()
  }, [enabled])
}

export function messageOf(error: unknown): string {
  const { rawMessage } = ConnectError.from(error)
  const text = rawMessage || 'Nodekeep does not answer'
  const sentence = text.charAt(0).toUpperCase() + text.slice(1)
  return /[.!?]$/.test(sentence) ? sentence : `${sentence}.`
}

/** Whether another attempt gets the same answer. */
export const isFinal = (error: unknown) => [Code.NotFound, Code.PermissionDenied, Code.Unauthenticated].includes(ConnectError.from(error).code)

export function isSignedOut(error: unknown): boolean {
  return error !== null && ConnectError.from(error).code === Code.Unauthenticated
}

export { Topic }
