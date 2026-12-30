import { type LinkProps, type RouterHistory, useRouter } from '@tanstack/react-router'

declare module '@tanstack/react-router' {
  interface HistoryState {
    /** Where OK leads if the run has succeeded, instead of back. */
    then?: LinkProps
  }
}

/** The addresses in the history of this tab, by their index. Loading the page again forgets them. */
const visited: (string | undefined)[] = []

/** Remembers where the user has been. */
export function rememberPages(history: RouterHistory) {
  const remember = () => (visited[history.location.state.__TSR_index] = history.location.href)
  remember()
  history.subscribe(remember)
}

/** Returns a function that leaves the page of a run, to where it was started. */
export function useWayBack() {
  const router = useRouter()
  return (succeeded: boolean) => {
    const { then, __TSR_index: here } = router.history.location.state
    if (!succeeded || !then) {
      if (router.history.canGoBack()) router.history.back()
      else void router.navigate({ to: '/history', replace: true })
      return
    }
    // The page that the user has seen before still has its filter, and nothing remains of a form in between.
    const { href } = router.buildLocation(then)
    const index = visited.findLastIndex((page, index) => index < here && (page === href || page?.startsWith(`${href}?`)))
    if (index >= 0) router.history.go(index - here)
    else void router.navigate({ ...then, replace: true })
  }
}
