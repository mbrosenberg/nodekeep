import { Navigate, Outlet, useRouter, useRouterState } from '@tanstack/react-router'
import { isSignedOut } from '../api'
import { StartPage } from '../pages/start'
import { useSession } from '../pages/use-session'
import { Load, Page } from './parts'
import { Shell, VisitorShell } from './shell'

/** Everything but the sign-in is for users who are signed in. */
export function Root() {
  const signsIn = useRouterState({ select: (state) => state.location.pathname === '/sign-in' })
  return signsIn ? <Outlet /> : <SignedIn />
}

function SignedIn() {
  const router = useRouter()
  const session = useSession()
  if (isSignedOut(session.error)) return <Navigate to="/sign-in" search={{ return_to: router.state.location.href }} />
  return (
    <Load from={session}>
      {(session) =>
        session.user?.admin ? (
          <Shell session={session}>
            <Outlet />
          </Shell>
        ) : (
          <VisitorShell>
            <StartPage />
          </VisitorShell>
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
