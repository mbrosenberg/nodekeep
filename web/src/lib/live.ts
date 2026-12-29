import { createContext, use } from 'react'
import type { AppStatus, ContainerList, GitStatus, HostStatus, Run } from '../api/client'
import type { RunKind } from './runs'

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
  git?: GitStatus
  gitError?: string
  /** Runs that started or changed since the page loaded, by ID. */
  runs: Readonly<Record<string, Run>>
  /** Takes over what the response to an action contains. */
  receiveGit: (git: GitStatus) => void
  receiveRun: (run: Run) => void
}

export const initialLive: Live = {
  connection: 'connecting',
  apps: {},
  runs: {},
  receiveGit: () => undefined,
  receiveRun: () => undefined,
}

export const LiveContext = createContext<Live>(initialLive)

export function useLive(): Live {
  return use(LiveContext)
}

/** A text that changes whenever a run starts or ends, but not in between. */
export function useRunsVersion(): string {
  return Object.values(useLive().runs)
    .map(({ id, status }) => `${id} ${status}`)
    .join()
}

/**
 * A text that changes whenever a run ends, which is when the host may be
 * different. With kinds, other runs do not count.
 */
export function useFinishedRuns(...kinds: RunKind[]): string {
  return Object.values(useLive().runs)
    .filter(({ kind, status }) => status !== 'running' && (kinds.length === 0 || kinds.some((wanted) => wanted === kind)))
    .map(({ id }) => id)
    .join()
}
