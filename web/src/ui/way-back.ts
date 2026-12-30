import { type LinkProps, type RouterHistory, useNavigate, useRouter } from '@tanstack/react-router'

declare module '@tanstack/react-router' {
  interface HistoryState {
    /** Where OK leads if the run has succeeded, instead of back. */
    then?: Then
  }
}

export interface Then {
  page: LinkProps
  /** To where the page of the change was opened from, and to page only if there is no such place. */
  leave?: boolean
}

/** The addresses in the history of this tab, by their index. Loading the page again forgets them. */
const visited: (string | undefined)[] = []

/** Remembers where the user has been. */
export function rememberPages(history: RouterHistory) {
  const remember = () => (visited[history.location.state.__TSR_index] = history.location.href)
  remember()
  history.subscribe(remember)
}

/** Returns a function that goes to where this page was opened from, or to its parent. */
export function useLeave(parent: LinkProps) {
  const router = useRouter()
  return () => {
    if (router.history.canGoBack()) router.history.back()
    else void router.navigate({ ...parent, replace: true })
  }
}

/** Returns a function that leaves the page of a run, to where it was started. */
export function useWayBack() {
  const router = useRouter()
  const back = useLeave({ to: '/history' })
  return (succeeded: boolean) => {
    const { then, __TSR_index: here } = router.history.location.state
    if (!succeeded || !then) return back()
    if (then.leave && here > 1) return router.history.go(-2)
    // The page that the user has seen before still has its filter, and nothing remains of a form in between.
    const { href } = router.buildLocation(then.page)
    const index = visited.findLastIndex((page, index) => index < here && (page === href || page?.startsWith(`${href}?`)))
    if (index >= 0) router.history.go(index - here)
    else void router.navigate({ ...then.page, replace: true })
  }
}

/** Returns a function that changes what a page shows. It stays in the address, so that the way back leads to the same. */
export function useShow() {
  const navigate = useNavigate()
  return (search: Record<string, unknown>) => void navigate({ to: '.', search: search as never, replace: true, resetScroll: false })
}
