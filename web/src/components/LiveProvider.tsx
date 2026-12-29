import { useEffect, useState, type ReactNode } from 'react'
import { errorMessage, get, type AppStatusEvent, type ContainerList, type HostStatus } from '../api/client'
import { LiveContext, type Live } from '../lib/live'

const RETRY_MS = 10_000

/**
 * Keeps live state up to date through the event stream. Mount it with a key that
 * changes with the user, so that data of an administrator never outlives a
 * change of roles.
 */
export function LiveProvider({ admin, children }: { admin: boolean; children: ReactNode }) {
  const [live, setLive] = useState<Live>({ connection: 'connecting', apps: {} })

  useEffect(() => {
    const controller = new AbortController()
    let source: EventSource | undefined
    let retry: number | undefined
    const update = (change: Partial<Live>) => setLive((previous) => ({ ...previous, ...change }))
    const setHost = (value: HostStatus) => update({ host: { value, receivedAt: Date.now() }, hostError: undefined })
    const setContainers = (containers: ContainerList) => update({ containers, containersError: undefined })

    // The stream sends the current state too, but only a request reports errors.
    const load = (background: boolean) => {
      if (!admin) return
      get('/api/v1/admin/host', controller.signal, background).then(setHost, (cause: unknown) => {
        if (!controller.signal.aborted) update({ hostError: errorMessage(cause) })
      })
      get('/api/v1/admin/containers', controller.signal, background).then(setContainers, (cause: unknown) => {
        if (!controller.signal.aborted) update({ containersError: errorMessage(cause) })
      })
    }

    const connect = () => {
      source = new EventSource('/api/v1/events')
      const on = <T,>(name: string, handle: (data: T) => void) => {
        source?.addEventListener(name, (event: MessageEvent<string>) => handle(JSON.parse(event.data) as T))
      }
      on('connected', () => update({ connection: 'live' }))
      on<AppStatusEvent>('app.status', ({ appId, status }) => {
        setLive((previous) => ({ ...previous, apps: { ...previous.apps, [appId]: status } }))
      })
      on<HostStatus>('host.status', setHost)
      on<ContainerList>('containers.status', setContainers)
      source.onerror = () => {
        if (source?.readyState !== EventSource.CLOSED) {
          // The browser reconnects by itself.
          update({ connection: 'connecting' })
          return
        }
        update({ connection: 'offline' })
        // The stream cannot tell why it was refused. This request can: if the
        // session has ended, it brings up the sign-in page.
        get('/api/v1/me', controller.signal, true).catch(() => undefined)
        retry = window.setTimeout(() => {
          load(true)
          connect()
        }, RETRY_MS)
      }
    }

    load(false)
    connect()
    return () => {
      controller.abort()
      source?.close()
      window.clearTimeout(retry)
    }
  }, [admin])

  return <LiveContext value={live}>{children}</LiveContext>
}
