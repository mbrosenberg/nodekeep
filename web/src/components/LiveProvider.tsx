import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { errorMessage, get, type AppStatusEvent, type ContainerList, type GitStatus, type HostStatus, type Resource, type ResourcePath, type Run } from '../api/client'
import { initialLive, LiveContext, type Live } from '../lib/live'
import { latestRun } from '../lib/runs'

const RETRY_MS = 10_000

/**
 * Keeps live state up to date through the event stream. Mount it with a key that
 * changes with the user, so that data of an administrator never outlives a
 * change of roles.
 */
export function LiveProvider({ admin, children }: { admin: boolean; children: ReactNode }) {
  const [live, setLive] = useState<Live>(initialLive)
  const receive = useMemo(
    () => ({
      receiveGit: (git: GitStatus) => setLive((previous) => ({ ...previous, git, gitError: undefined })),
      receiveRun: (run: Run) =>
        setLive((previous) => ({ ...previous, runs: { ...previous.runs, [run.id]: latestRun(previous.runs[run.id], run) } })),
    }),
    [],
  )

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
      const request = <Path extends ResourcePath>(path: Path, handle: (data: Resource<Path>) => void, error: 'hostError' | 'containersError' | 'gitError') => {
        get(path, controller.signal, background).then(handle, (cause: unknown) => {
          if (!controller.signal.aborted) update({ [error]: errorMessage(cause) })
        })
      }
      request('/api/v1/admin/host', setHost, 'hostError')
      request('/api/v1/admin/containers', setContainers, 'containersError')
      request('/api/v1/admin/git', receive.receiveGit, 'gitError')
    }

    // The stream does not repeat what happened to runs before it was connected. A
    // run in progress may not have news for a long time.
    const catchUp = () => {
      get('/api/v1/admin/runs?limit=100', controller.signal, true).then(
        ({ runs }) => {
          setLive((previous) => {
            const relevant = runs.filter(({ id, status }) => id in previous.runs || status === 'running')
            if (relevant.length === 0) return previous
            return { ...previous, runs: { ...previous.runs, ...Object.fromEntries(relevant.map((run) => [run.id, latestRun(previous.runs[run.id], run)])) } }
          })
        },
        () => undefined,
      )
    }

    const connect = () => {
      source = new EventSource('/api/v1/events')
      const on = <T,>(name: string, handle: (data: T) => void) => {
        source?.addEventListener(name, (event: MessageEvent<string>) => handle(JSON.parse(event.data) as T))
      }
      on('connected', () => {
        update({ connection: 'live' })
        if (admin) catchUp()
      })
      on<AppStatusEvent>('app.status', ({ appId, status }) => {
        setLive((previous) => ({ ...previous, apps: { ...previous.apps, [appId]: status } }))
      })
      on<HostStatus>('host.status', setHost)
      on<ContainerList>('containers.status', setContainers)
      on<GitStatus>('git.status', receive.receiveGit)
      on<Run>('run.updated', receive.receiveRun)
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
  }, [admin, receive])

  const value = useMemo(() => ({ ...live, ...receive }), [live, receive])
  return <LiveContext value={value}>{children}</LiveContext>
}
