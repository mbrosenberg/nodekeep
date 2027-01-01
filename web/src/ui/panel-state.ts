import { type AnyRouter, useRouter, useSearch } from '@tanstack/react-router'
import { useLayoutEffect, useMemo, useRef } from 'react'
import { createStore, useStore } from '../store'
import { isSavedBy } from './draft'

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
export const isPanelOpen = (router: AnyRouter) => hasForm() || isRunShown(router)

export function usePanel() {
  const router = useRouter()
  return useMemo(() => ({ show: (run: string) => void showInPanel(router, run), close: () => void showInPanel(router, undefined) }), [router])
}

/** A form that the open page shows in the panel. */
export interface OpenForm {
  /** Leaves the form without saving it. */
  leave: () => void
}

const openForm = createStore<OpenForm | undefined>(undefined)
const host = createStore<HTMLElement | null>(null)

export const hasForm = () => openForm.get() !== undefined

/** The form in the panel, if there is one. */
export const useOpenForm = () => useStore(openForm)

/** Where the panel has its space for a form. */
export const setFormHost = host.set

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
    openForm.set(own)
    // Whoever opens a form wants to see that, and not the run from before. One that has just been saved begins anew while its run is there.
    const { run } = router.state.location.search as { run?: string }
    if (run !== undefined && !isSavedBy(run)) void showInPanel(router, undefined)
    return () => {
      if (openForm.get() === own) openForm.set(undefined)
      // The keyboard goes back to where it was before the form.
      if (opener instanceof HTMLElement && opener.isConnected) opener.focus({ preventScroll: true })
    }
  }, [router])
  return useStore(host)
}
