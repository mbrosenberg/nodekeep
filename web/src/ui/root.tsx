import { Navigate, Outlet, useRouterState } from '@tanstack/react-router'
import { api, isSignedOut, Topic, useCall } from '../api'
import { Load, Page } from './parts'
import { Shell } from './shell'

/** Everything but the sign-in is for users who are signed in. */
export function Root() {
  const location = useRouterState({ select: (state) => state.location })
  return location.pathname === '/sign-in' ? <Outlet /> : <SignedIn href={location.href} />
}

function SignedIn({ href }: { href: string }) {
  const session = useCall(['session'], (signal) => api.getSession({}, { signal }), { topics: [Topic.RUNS] })
  if (isSignedOut(session.error)) return <Navigate to="/sign-in" search={{ return_to: href }} />
  return (
    <Load from={session}>
      {(session) => (
        <Shell session={session}>
          <Outlet />
        </Shell>
      )}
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
