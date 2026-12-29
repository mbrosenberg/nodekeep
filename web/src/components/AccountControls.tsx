import { useState } from 'react'
import { ApiError, isAdmin, type DemoRole } from '../api/client'
import { useAccount } from '../lib/account'
import { Icon } from './Icon'
import { Avatar } from './ui'

const demoRoles: { role: DemoRole; label: string }[] = [
  { role: 'admin', label: 'Admin' },
  { role: 'member', label: 'Member' },
]

/** Role switcher in demo mode, user name, and sign-out button. */
export function AccountControls({ compact = false }: { compact?: boolean }) {
  const { user, switchRole, signOut } = useAccount()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const current: DemoRole = isAdmin(user) ? 'admin' : 'member'

  const run = async (action: () => Promise<void>) => {
    setBusy(true)
    setError(undefined)
    try {
      await action()
    } catch (cause) {
      setError(cause instanceof ApiError ? cause.message : 'Something went wrong.')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex min-w-0 items-center gap-2.5">
      {error && (
        <span role="alert" className="truncate text-xs text-rose">
          {error}
        </span>
      )}
      {user.authentication.method === 'demo' && (
        <div role="group" aria-label="Demo role" className="inline-flex rounded-full border border-line bg-rail p-0.5">
          {demoRoles.map(({ role, label }) => (
            <button
              key={role}
              type="button"
              aria-pressed={role === current}
              disabled={busy}
              onClick={() => role !== current && void run(() => switchRole(role))}
              className={`h-6 touch-target rounded-full px-2.5 text-[11.5px] font-semibold ${
                role === current ? 'bg-raised text-ink ring-1 ring-line-strong' : 'text-muted hover:text-ink'
              }`}
            >
              {label}
            </button>
          ))}
        </div>
      )}
      <div className={`items-center gap-2.5 whitespace-nowrap ${compact ? 'hidden xl:flex' : 'hidden sm:flex'}`}>
        <div className="text-right">
          <b className="block text-[13px] leading-tight font-semibold">{user.displayName}</b>
          <small className="block text-[11px] leading-tight text-faint">{current === 'admin' ? 'Admin' : 'Member'}</small>
        </div>
        <Avatar name={user.displayName} />
      </div>
      <button
        type="button"
        disabled={busy}
        onClick={() => void run(signOut)}
        title="Sign out"
        className={`inline-flex h-[30px] touch-target min-w-[40px] shrink-0 items-center justify-center gap-1.5 rounded-lg border border-line text-xs font-medium text-muted hover:text-ink lg:min-w-[30px] ${compact ? '' : 'lg:px-2.5'}`}
      >
        <Icon name="signOut" className="size-[15px]" />
        <span className={compact ? 'sr-only' : 'sr-only lg:not-sr-only'}>Sign out</span>
      </button>
    </div>
  )
}
