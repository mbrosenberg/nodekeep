import { type AnyRouter, type LinkProps, type RouterHistory, useNavigate, useRouter } from '@tanstack/react-router'
import { forgetEntries } from './draft'

declare module '@tanstack/react-router' {
  interface HistoryState {
    /** Where OK leads if the run has succeeded, instead of back. */
    way?: Way
  }
}

/**
 * Where a run leads that has succeeded: to where the page of the change was opened from, or to
 * another page. Without a place before, leave leads to its page too.
 */
export type Then = { leave: LinkProps } | { to: LinkProps }

/** An entry of the history of this tab, or a page that is not there. */
export type Way = number | LinkProps

/** The addresses in the history of this tab, by their index. Loading the page again forgets them. */
const visited: (string | undefined)[] = []

/** Remembers where the user has been, and what they have changed in the forms there. */
export function rememberPages(history: RouterHistory) {
  const remember = () => (visited[history.location.state.__TSR_index] = history.location.href)
  remember()
  history.subscribe(({ location: { pathname, state }, action: { type } }) => {
    const here = state.__TSR_index
    // A new page takes the place of all that came after the one before. A filter only changes the address.
    if (type === 'PUSH') forgetEntries((index) => index >= here)
    else if (type === 'REPLACE' && visited[here]?.split(/[?#]/)[0] !== pathname) forgetEntries((index) => index === here)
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

/** Finds the way at the start of a change, because the history can look different at its end. */
export function wayTo(router: AnyRouter, then: Then): Way {
  const here = router.history.location.state.__TSR_index
  if ('leave' in then) return here > 0 ? here - 1 : then.leave
  // The page that the user has seen before still has its filter.
  const { href } = router.buildLocation(then.to)
  const index = visited.findLastIndex((page, index) => index <= here && (page === href || page?.startsWith(`${href}?`)))
  return index < 0 ? then.to : index
}

/** Returns a function that leaves the page of a run, to where it was started. */
export function useWayBack() {
  const router = useRouter()
  const back = useLeave({ to: '/history' })
  return (succeeded: boolean) => {
    const { way, __TSR_index: here } = router.history.location.state
    if (!succeeded || way === undefined) back()
    else if (typeof way === 'number') router.history.go(way - here)
    else void router.navigate({ ...way, replace: true })
  }
}

/** Returns a function that changes a part of what a page shows. It stays in the address, so that the way back leads to the same. */
export function useShow<Shown extends object>() {
  const navigate = useNavigate()
  return (changed: Partial<Shown>) => void navigate({ to: '.', search: ((shown: object) => ({ ...shown, ...changed })) as never, replace: true, resetScroll: false })
}
