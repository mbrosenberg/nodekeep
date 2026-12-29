import { createContext, use } from 'react'
import type { AppStatus, ContainerList, HostStatus } from '../api/client'

export type Connection = 'connecting' | 'live' | 'offline'

export interface Live {
  connection: Connection
  /** Statuses of launcher applications that changed since the page loaded. */
  apps: Readonly<Record<string, AppStatus>>
  /**
   * The host and the time its status arrived, by the clock of this browser.
   * Available to administrators only, like containers.
   */
  host?: { value: HostStatus; receivedAt: number }
  hostError?: string
  containers?: ContainerList
  containersError?: string
}

export const LiveContext = createContext<Live>({ connection: 'connecting', apps: {} })

export function useLive(): Live {
  return use(LiveContext)
}
