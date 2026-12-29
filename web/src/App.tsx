import { lazy, Suspense, useEffect, useState } from 'react'
import { ApiError, errorMessage, get, isAdmin, logout, SESSION_ENDED, setDemoRole, type CurrentUser, type DemoRole } from './api/client'
import { ErrorBoundary } from './components/ErrorBoundary'
import { Link } from './components/Link'
import { LiveProvider } from './components/LiveProvider'
import { Screen } from './components/Screen'
import { Launcher } from './launcher/Launcher'
import { AccountContext } from './lib/account'
import { navigate, usePath } from './lib/router'
import { StepUpResult } from './components/StepUpResult'
import { STEP_UP_RESULT_PATH } from './lib/stepUp'
import { useResource } from './lib/useResource'

const button = 'inline-flex h-10 items-center rounded-[10px] bg-emerald px-5 text-sm font-semibold text-[#03130d] hover:bg-mint'

// The administration area is a separate download, which browsers of members
// never request.
const AdminShell = lazy(() => import('./admin/AdminShell'))

type Session =
  | { phase: 'loading' }
  | { phase: 'signed-out'; reason: 'none' | 'failed' | 'left' }
  | { phase: 'failed'; message: string }
  | { phase: 'active'; user: CurrentUser }

export function App() {
  // The identity provider returns here in a window of its own, which needs
  // neither a session nor data.
  return usePath() === STEP_UP_RESULT_PATH ? <StepUpResult /> : <Main />
}

function Main() {
  const [session, setSession] = useState<Session>({ phase: 'loading' })
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    get('/api/v1/me', controller.signal).then(
      (user) => setSession({ phase: 'active', user }),
      (cause: unknown) => {
        // The SESSION_ENDED event takes care of missing sessions.
        if (controller.signal.aborted || (cause instanceof ApiError && cause.status === 401)) return
        setSession({ phase: 'failed', message: errorMessage(cause) })
      },
    )
    return () => controller.abort()
  }, [attempt])

  useEffect(() => {
    const end = () => {
      const failed = new URLSearchParams(window.location.search).get('login') === 'failed'
      setSession((previous) =>
        previous.phase === 'signed-out' ? previous : { phase: 'signed-out', reason: failed ? 'failed' : 'none' },
      )
    }
    window.addEventListener(SESSION_ENDED, end)
    return () => window.removeEventListener(SESSION_ENDED, end)
  }, [])

  const switchRole = async (role: DemoRole) => {
    const user = await setDemoRole(role)
    if (!isAdmin(user)) navigate('/')
    setSession({ phase: 'active', user })
  }
  const signOut = async () => {
    try {
      await logout()
    } catch (cause) {
      // Without a session there is nothing left to end.
      if (!(cause instanceof ApiError && cause.status === 401)) throw cause
    }
    navigate('/', { replace: true })
    setSession({ phase: 'signed-out', reason: 'left' })
  }

  switch (session.phase) {
    case 'loading':
      return <Loading />
    case 'failed':
      return (
        <Screen title="Something went wrong">
          <p className="text-muted">{session.message}</p>
          <button
            type="button"
            className={button}
            onClick={() => {
              setSession({ phase: 'loading' })
              setAttempt((previous) => previous + 1)
            }}
          >
            Try again
          </button>
        </Screen>
      )
    case 'signed-out':
      return <SignIn reason={session.reason} />
    case 'active':
      return <Signed key={`${session.user.id} ${session.user.roles.join()}`} user={session.user} switchRole={switchRole} signOut={signOut} />
  }
}

function Loading() {
  return (
    <p role="status" className="grid min-h-dvh place-items-center text-muted">
      Loading…
    </p>
  )
}

function SignIn({ reason }: { reason: 'none' | 'failed' | 'left' }) {
  const path = usePath()
  // The parameters say which part of the page to open, such as the review of a stack.
  const login = path === '/' ? '/auth/login' : `/auth/login?returnTo=${encodeURIComponent(path + window.location.search)}`
  return (
    <Screen title={reason === 'left' ? 'You are signed out' : 'Sign in to Nodekeep'}>
      {reason === 'failed' ? (
        <p role="alert" className="text-rose">
          The sign-in did not succeed. Try again, or ask your administrator for help.
        </p>
      ) : (
        <p className="text-muted">Nodekeep uses the single sign-on of this server.</p>
      )}
      <a href={login} className={`mt-2 ${button}`}>
        Sign in
      </a>
    </Screen>
  )
}

interface SignedProps {
  user: CurrentUser
  switchRole: (role: DemoRole) => Promise<void>
  signOut: () => Promise<void>
}

function Signed({ user, switchRole, signOut }: SignedProps) {
  const path = usePath()
  const admin = isAdmin(user)
  const { data: launcher, error: launcherError } = useResource('/api/v1/launcher')

  let page
  if (path === '/') {
    page = <Launcher />
  } else if (path !== '/admin' && !path.startsWith('/admin/')) {
    page = <Unavailable title="Page not found" detail="There is nothing at this address." />
  } else if (!admin) {
    page = <Unavailable title="Administrators only" detail="Your account does not have access to this area." />
  } else {
    page = (
      <ErrorBoundary>
        <Suspense fallback={<Loading />}>
          <AdminShell path={path} />
        </Suspense>
      </ErrorBoundary>
    )
  }
  return (
    <AccountContext value={{ user, launcher, launcherError, switchRole, signOut }}>
      <LiveProvider admin={admin}>{page}</LiveProvider>
    </AccountContext>
  )
}

function Unavailable({ title, detail }: { title: string; detail: string }) {
  return (
    <Screen title={title}>
      <p className="text-muted">{detail}</p>
      <Link href="/" className={`mt-2 ${button}`}>
        Back to the launcher
      </Link>
    </Screen>
  )
}
