import { useSyncExternalStore } from 'react'

const NAVIGATED = 'nodekeep:navigated'

function subscribe(onChange: () => void): () => void {
  window.addEventListener('popstate', onChange)
  window.addEventListener(NAVIGATED, onChange)
  return () => {
    window.removeEventListener('popstate', onChange)
    window.removeEventListener(NAVIGATED, onChange)
  }
}

/** Current path without a trailing slash. */
export function usePath(): string {
  const path = useSyncExternalStore(subscribe, () => window.location.pathname)
  return path === '/' ? path : path.replace(/\/+$/, '')
}

/**
 * A parameter in the address of the page, and a function that changes or removes
 * it. A change adds no entry to the history: going back leaves the page.
 */
export function useSearchParam(name: string): [value: string | undefined, set: (value: string | undefined) => void] {
  const search = useSyncExternalStore(subscribe, () => window.location.search)
  return [new URLSearchParams(search).get(name) ?? undefined, (value) => replaceSearchParam(name, value)]
}

/** Changes or removes a parameter in the address of the page, and keeps the others. */
export function replaceSearchParam(name: string, value: string | undefined): void {
  const parameters = new URLSearchParams(window.location.search)
  if (value === undefined) parameters.delete(name)
  else parameters.set(name, value)
  const search = parameters.toString()
  window.history.replaceState(null, '', window.location.pathname + (search && `?${search}`))
  window.dispatchEvent(new Event(NAVIGATED))
}

export function navigate(to: string, options?: { replace?: boolean }): void {
  if (options?.replace) window.history.replaceState(null, '', to)
  else window.history.pushState(null, '', to)
  window.scrollTo(0, 0)
  window.dispatchEvent(new Event(NAVIGATED))
}
