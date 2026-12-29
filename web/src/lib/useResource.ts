import { useEffect, useRef, useState } from 'react'
import { errorMessage, get, type Resource, type ResourcePath } from '../api/client'

const RETRY_MS = 10_000

/**
 * Time between two requests, or none if the resource is not going to change. A
 * function decides after each response, and must be the same in every render.
 */
type Refresh<T> = number | undefined | ((data: T) => number | undefined)

export interface ResourceState<T> {
  data?: T
  error?: string
}

/** Loads what key stands for. After the first time, it gets the previous data. */
type Load<Key, T> = (key: Key, signal: AbortSignal, background: boolean, previous?: T) => Promise<T>

/**
 * Loads a resource and, if refresh is set, reloads it that long after each
 * response. It also reloads when version changes. After a failure it tries again
 * in any case, and the last data stays available next to the error.
 */
export function useResource<Path extends ResourcePath>(path: Path, refresh?: Refresh<Resource<Path>>, version?: unknown): ResourceState<Resource<Path>> {
  return useLoaded<Path, Resource<Path>>(path, get, refresh, version)
}

/** Like useResource, for data that a function provides. The function must be the same in every render. */
export function useLoaded<Key extends string, T>(key: Key, load: Load<Key, T>, refresh?: Refresh<T>, version?: unknown): ResourceState<T> {
  const [state, setState] = useState<ResourceState<T> & { key: Key }>({ key })
  const known = useRef<{ key: Key; data?: T }>(undefined)
  const reload = useRef<() => void>(undefined)

  useEffect(() => {
    const controller = new AbortController()
    let timer: number | undefined
    const previous = known.current?.key === key ? known.current : undefined
    const current: { key: Key; data?: T } = previous ?? { key }
    known.current = current
    let loading = false
    let outdated = false
    const update = async (background: boolean) => {
      window.clearTimeout(timer)
      loading = true
      outdated = false
      let delay = typeof refresh === 'number' ? refresh : undefined
      try {
        const data = await load(key, controller.signal, background, current.data)
        if (controller.signal.aborted) return
        current.data = data
        setState({ key, data })
        if (typeof refresh === 'function') delay = refresh(data)
      } catch (cause) {
        if (controller.signal.aborted) return
        setState({ key, data: current.data, error: errorMessage(cause) })
        delay ??= RETRY_MS
      }
      loading = false
      if (outdated) void update(true)
      else if (delay !== undefined) timer = window.setTimeout(() => void update(true), delay)
    }
    reload.current = () => {
      if (loading) outdated = true
      else void update(true)
    }
    // Only a new key is the result of a user's action.
    void update(previous !== undefined)
    return () => {
      controller.abort()
      window.clearTimeout(timer)
    }
  }, [key, load, refresh])

  // A request in progress is not canceled. Otherwise, a version that changes
  // faster than the server answers would keep anything from being shown.
  const seen = useRef(version)
  useEffect(() => {
    if (seen.current === version) return
    seen.current = version
    reload.current?.()
  }, [version])

  // Never show the data of another key while the new one loads.
  return state.key === key ? state : {}
}
