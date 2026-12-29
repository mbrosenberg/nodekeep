import { createContext, use } from 'react'
import type { CurrentUser, DemoRole, Launcher } from '../api/client'

export interface Account {
  user: CurrentUser
  launcher?: Launcher
  launcherError?: string
  switchRole: (role: DemoRole) => Promise<void>
  signOut: () => Promise<void>
}

export const AccountContext = createContext<Account | null>(null)

export function useAccount(): Account {
  const account = use(AccountContext)
  if (!account) throw new Error('useAccount requires an AccountContext')
  return account
}
