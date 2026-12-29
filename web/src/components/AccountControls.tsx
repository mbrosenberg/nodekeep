import { useState } from 'react'
import { ApiError, isAdmin, type DemoRole } from '../api/client'
import { useAccount } from '../lib/account'
import { Icon } from './Icon'
import { Avatar } from './ui'

const demoRoles: { role: DemoRole; label: string }[] = [
  { role: 'admin', label: 'Admin' },
  { role: 'member', label: 'Member' },
]

interface Props {
  /** With compact, the name is shown on very large screens only. */
  compact?: boolean
  /** A card for the end of a sidebar, with what the name stands next to, such as the host. */
  card?: boolean
  detail?: string
}

/** Role switcher in demo mode, user name, and sign-out button. */
export function AccountControls({ compact = false, card = false, detail }: Props) {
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

  const failure = error && (
    <span role="alert" className="truncate text-xs text-rose">
      {error}
    </span>
  )
  const roles = user.authentication.method === 'demo' && (
    <div role="group" aria-label="Demo role" className={`rounded-full border border-line bg-rail p-0.5 ${card ? 'grid grid-cols-2' : 'inline-flex'}`}>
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
  )
  const leave = (
    <button
      type="button"
      disabled={busy}
      onClick={() => void run(signOut)}
      title="Sign out"
      className={`inline-flex h-[30px] touch-target min-w-[44px] shrink-0 items-center justify-center gap-1.5 rounded-lg border border-line text-xs font-medium text-muted hover:text-ink lg:min-w-[30px] ${compact || card ? '' : 'lg:px-2.5'}`}
    >
      <Icon name="signOut" className="size-[15px]" />
      <span className={compact || card ? 'sr-only' : 'sr-only lg:not-sr-only'}>Sign out</span>
    </button>
  )

  if (card) {
    return (
      <div className="flex flex-col gap-2">
        {failure}
        {roles}
        <div className="flex min-w-0 items-center gap-2.5 rounded-[10px] border border-line bg-surface/70 p-2">
          <Avatar name={user.displayName} />
          <div className="min-w-0 flex-1 leading-tight">
            <b className="block truncate text-[13px] font-medium">{user.displayName}</b>
            {detail && (
              <small className="block truncate font-mono text-[11px] text-muted" title={detail}>
                {detail}
              </small>
            )}
          </div>
          {leave}
        </div>
      </div>
    )
  }
  return (
    <div className="flex min-w-0 items-center gap-2.5">
      {failure}
      {roles}
      <div className={`items-center gap-2.5 whitespace-nowrap ${compact ? 'hidden xl:flex' : 'hidden sm:flex'}`}>
        <div className="text-right">
          <b className="block text-[13px] leading-tight font-semibold">{user.displayName}</b>
          <small className="block text-[11px] leading-tight text-faint">{current === 'admin' ? 'Admin' : 'Member'}</small>
        </div>
        <Avatar name={user.displayName} />
      </div>
      {leave}
    </div>
  )
}
