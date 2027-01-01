import { Navigate, Outlet, useRouter, useRouterState } from '@tanstack/react-router'
import { useEffect } from 'react'
import { isSignedOut, useEvents } from '../api'
import { StartPage } from '../pages/start'
import { useSession } from '../pages/use-session'
import { forgetEntries } from './draft'
import { Load, Page } from './parts'
import { Shell } from './shell'

/** Everything but the sign-in is for users who are signed in. */
export function Root() {
  const signsIn = useRouterState({ select: (state) => state.location.pathname === '/sign-in' })
  return signsIn ? <Outlet /> : <SignedIn />
}

function SignedIn() {
  const router = useRouter()
  const showsApps = useRouterState({ select: (state) => state.location.pathname === '/start' })
  const session = useSession()
  useEvents(session.data?.user?.admin ?? false)
  const ended = isSignedOut(session.error)
  // Nobody finds a password of a form in the memory of the page after the session.
  useEffect(() => {
    if (ended) forgetEntries(() => true)
  }, [ended])
  if (ended) return <Navigate to="/sign-in" search={{ return_to: router.state.location.href }} />
  return (
    <Load from={session}>
      {(session) =>
        session.user?.admin && !showsApps ? (
          <Shell session={session}>
            <Outlet />
          </Shell>
        ) : (
          // Whoever is no administrator may see nothing else, whatever the address is.
          <StartPage session={session} />
        )
      }
    </Load>
  )
}

/** The page for an address that leads nowhere. */
export function NotFound() {
  return (
    <Page title="Not found" text="There is no such page.">
      {null}
    </Page>
  )
}
