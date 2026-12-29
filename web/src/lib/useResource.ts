import { useEffect, useState } from 'react'
import { errorMessage, get, type Resource, type ResourcePath } from '../api/client'

const RETRY_MS = 10_000

export interface ResourceState<T> {
  data?: T
  error?: string
}

/**
 * Loads a resource and, if refreshMs is set, reloads it that long after each
 * response. After a failure it tries again in any case, and the last data stays
 * available next to the error.
 */
export function useResource<Path extends ResourcePath>(path: Path, refreshMs?: number): ResourceState<Resource<Path>> {
  const [state, setState] = useState<ResourceState<Resource<Path>> & { path: Path }>({ path })

  useEffect(() => {
    const controller = new AbortController()
    let timer: number | undefined
    const load = async (background: boolean) => {
      let delay = refreshMs
      try {
        const data = await get(path, controller.signal, background)
        if (controller.signal.aborted) return
        setState({ path, data })
      } catch (cause) {
        if (controller.signal.aborted) return
        setState((previous) => ({ path, data: previous.path === path ? previous.data : undefined, error: errorMessage(cause) }))
        delay ??= RETRY_MS
      }
      if (delay !== undefined) timer = window.setTimeout(() => void load(true), delay)
    }
    void load(false)
    return () => {
      controller.abort()
      window.clearTimeout(timer)
    }
  }, [path, refreshMs])

  // Never show the data of another path while the new one loads.
  return state.path === path ? state : {}
}
