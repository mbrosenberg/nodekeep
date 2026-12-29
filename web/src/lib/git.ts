import type { GitStatus, Stack } from '../api/client'
import type { Status } from './containers'

export function shortSha(sha: string): string {
  return sha.slice(0, 7)
}

const syncStates: Record<GitStatus['sync_state'], Status> = {
  not_configured: { tone: 'muted', label: 'Not set up' },
  not_synced: { tone: 'muted', label: 'Not synced yet' },
  syncing: { tone: 'info', label: 'Syncing' },
  synced: { tone: 'ok', label: 'Synced' },
  dirty: { tone: 'warn', label: 'Uncommitted changes' },
  failed: { tone: 'fail', label: 'Sync failed' },
}

export function syncStatus({ sync_state: state }: Pick<GitStatus, 'sync_state'>): Status {
  return syncStates[state]
}

/** How many stacks differ from the repository. */
export function driftStatus(count: number | null): Status {
  if (count === null) return { tone: 'muted', label: 'Drift unknown' }
  return count === 0 ? { tone: 'ok', label: 'No drift' } : { tone: 'warn', label: `${count} drift` }
}

export function runningContainers({ running_containers: running, total_containers: total }: Stack): string {
  return `${running} of ${total} containers running`
}

/** One line about the configuration, for the launcher. */
export function summarizeGit(git: GitStatus): Status {
  const drift = driftStatus(git.drift_count)
  switch (git.sync_state) {
    case 'not_configured':
      return { tone: 'muted', label: 'Git is not set up' }
    case 'dirty':
      return { tone: 'warn', label: 'Uncommitted changes' }
    case 'failed':
      return { tone: 'fail', label: 'Git sync failed' }
    case 'syncing':
      return { tone: 'info', label: 'Git syncing…' }
    case 'not_synced':
      return { tone: drift.tone === 'ok' ? 'muted' : drift.tone, label: git.drift_count ? `Not synced · ${drift.label}` : 'Git not synced yet' }
    case 'synced':
      if (git.drift_count === 0) return { tone: 'ok', label: 'Git in sync' }
      return { tone: drift.tone, label: git.drift_count === null ? drift.label : `Git synced · ${drift.label}` }
  }
}

const drifts: Record<NonNullable<Stack['drift']>, Status> = {
  in_sync: { tone: 'ok', label: 'In sync' },
  drifted: { tone: 'warn', label: 'Drifted' },
  missing: { tone: 'info', label: 'Missing' },
  failed: { tone: 'fail', label: 'Failed' },
}

export function stackStatus({ drift }: Pick<Stack, 'drift'>): Status {
  return drift === null ? { tone: 'muted', label: 'Unknown' } : drifts[drift]
}

/** Where the review of a stack is. */
export function stackPath(name: string): string {
  return `/admin/apps?stack=${encodeURIComponent(name)}`
}
