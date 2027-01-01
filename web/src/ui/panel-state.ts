import { type AnyRouter, useRouter, useSearch } from '@tanstack/react-router'
import { useLayoutEffect, useMemo, useRef, useSyncExternalStore } from 'react'

/** Stands in the address for the list of all runs, in the place of the ID of one. */
export const allRuns = 'all'

/** Shows a run in the panel, or all of them, or closes it. It is no step in the history of the tab. */
export const showInPanel = (router: AnyRouter, run: string | undefined) =>
  router.navigate({ to: '.', search: (shown: object) => ({ ...shown, run }), hash: true, replace: true, resetScroll: false } as never)

/** The run in the panel, or allRuns. */
export const useShownRun = () => useSearch({ strict: false }).run

/** Whether the panel shows a run now, for whoever does not draw it. */
export const isRunShown = (router: AnyRouter) => (router.state.location.search as { run?: string }).run !== undefined

/** Whether the panel has something in it now. */
export const isPanelOpen = (router: AnyRouter) => form !== undefined || isRunShown(router)

export function usePanel() {
  const router = useRouter()
  return useMemo(() => ({ show: (run: string) => void showInPanel(router, run), close: () => void showInPanel(router, undefined) }), [router])
}

/** A form that the open page shows in the panel. */
export interface OpenForm {
  /** Leaves the form without saving it. */
  leave: () => void
}

let form: OpenForm | undefined
let host: HTMLElement | null = null
const listeners = new Set<() => void>()
const tell = () => listeners.forEach((listener) => listener())
const listen = (listener: () => void) => {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

export const hasForm = () => form !== undefined

/** The form in the panel, if there is one. */
export const useOpenForm = () => useSyncExternalStore(listen, () => form)

/** Where the panel has its space for a form. */
export const setFormHost = (element: HTMLElement | null) => {
  host = element
  tell()
}

/** Says that the open page has a form for the panel. Returns where that form goes. */
export function useFormHost(leave: () => void) {
  const router = useRouter()
  const latest = useRef(leave)
  useLayoutEffect(() => {
    latest.current = leave
  })
  useLayoutEffect(() => {
    const own = { leave: () => latest.current() }
    const opener = document.activeElement
    form = own
    tell()
    // Whoever opens a form wants to see that, and not the run from before.
    if (isRunShown(router)) void showInPanel(router, undefined)
    return () => {
      if (form === own) form = undefined
      tell()
      // The keyboard goes back to where it was before the form.
      if (opener instanceof HTMLElement && opener.isConnected) opener.focus({ preventScroll: true })
    }
  }, [router])
  return useSyncExternalStore(listen, () => host)
}
