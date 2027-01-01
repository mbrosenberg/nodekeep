import { type AnyRouter, deepEqual, defaultParseSearch, type LinkProps, type RouterHistory, useNavigate, useRouter } from '@tanstack/react-router'
import { forgetEntries } from './draft'
import { showInPanel } from './panel-state'

/**
 * Where a change leads once it is done, if its page makes no sense any more: to where the page was
 * opened from, or to another page. Without a place before, leave leads to its page too.
 */
export type Then = { leave: LinkProps } | { to: LinkProps }

interface Visited {
  pathname: string
  search: Record<string, unknown>
}

/** The pages in the history of this tab, by their index. Loading the page again forgets them. */
const visited: (Visited | undefined)[] = []

/** Remembers where the user has been, and what they have changed in the forms there. */
export function rememberPages(history: RouterHistory) {
  const remember = () => {
    const { pathname, search, state } = history.location
    visited[state.__TSR_index] = { pathname, search: defaultParseSearch(search) }
  }
  remember()
  history.subscribe(({ location: { pathname, state }, action: { type } }) => {
    const here = state.__TSR_index
    // A new page takes the place of all that came after the one before. A filter only changes the address.
    if (type === 'PUSH') forgetEntries((index) => index >= here)
    else if (type === 'REPLACE' && visited[here]?.pathname !== pathname) forgetEntries((index) => index === here)
    remember()
  })
}

/** Returns a function that goes to where this page was opened from, or to its parent. */
export function useLeave(parent: LinkProps) {
  const router = useRouter()
  return () => {
    if (router.history.canGoBack()) router.history.back()
    else void router.navigate({ ...parent, replace: true })
  }
}

/** Goes one step back, or some, and waits until the page is there. */
function goBack(router: AnyRouter, steps: number) {
  return new Promise<void>((resolve) => {
    const stop = router.subscribe('onResolved', () => {
      stop()
      resolve()
    })
    router.history.go(steps)
  })
}

/** Leads to the page for after a change. shown is the run that the panel goes on to show there. */
export async function goOn(router: AnyRouter, then: Then, shown: string | undefined) {
  const here = router.history.location.state.__TSR_index
  const to = 'leave' in then ? then.leave : then.to
  const { pathname, search } = router.buildLocation(to)
  const wanted = Object.entries(search).filter(([name]) => name !== 'run')
  // A page that the user has seen before still has its filter.
  const isIt = (page: Visited | undefined) => page?.pathname === pathname && wanted.every(([name, value]) => deepEqual(page.search[name], value))
  // The open page is left because of what it shows, such as an older version.
  const isOther = (page: Visited | undefined) => Object.keys(page?.search ?? {}).some((name) => name !== 'run' && !(name in search))
  const index = 'leave' in then ? (router.history.canGoBack() ? here - 1 : -1) : visited.findLastIndex((page, index) => index <= here && isIt(page) && !(index === here && isOther(page)))
  if (index < 0) return router.navigate({ ...to, search: { ...Object.fromEntries(wanted), run: shown }, replace: true } as never)
  if (index < here) await goBack(router, index - here)
  // Without a run of its own, the panel has again what it had there, such as the run that has asked for this.
  if (shown) await showInPanel(router, shown)
}

/** Returns a function that changes a part of what a page shows. It stays in the address, so that the way back leads to the same. */
export function useShow<Shown extends object>() {
  const navigate = useNavigate()
  return (changed: Partial<Shown>) => void navigate({ to: '.', search: ((shown: object) => ({ ...shown, ...changed })) as never, replace: true, resetScroll: false })
}
