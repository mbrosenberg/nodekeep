import type { Run } from '../api/client'
import type { Tone } from './tones'

export const runTones: Record<Run['status'], Tone> = { running: 'ok', succeeded: 'ok', failed: 'fail', canceled: 'muted' }

export const runStatuses: Record<Run['status'], string> = {
  running: 'Running',
  succeeded: 'Succeeded',
  failed: 'Failed',
  canceled: 'Canceled',
}

export const runKinds = {
  'git.sync': 'Git sync',
  'stack.apply': 'Stack apply',
  'container.restart': 'Container restart',
  'security.scan': 'Security scan',
  'backup.run': 'Backup',
  'backup.restore_test': 'Restore test',
  'updates.apply': 'Host updates',
  'baseline.check': 'Baseline check',
  'baseline.apply': 'Baseline apply',
  'image.update': 'Image update',
  'firewall.apply': 'Firewall apply',
  'self.upgrade': 'Nodekeep upgrade',
}

export type RunKind = keyof typeof runKinds

/** The name of a kind. A newer server may report others. */
export function runKindLabel(kind: string): string {
  return (runKinds as Partial<Record<string, string>>)[kind] ?? kind
}

/**
 * The later of two states of the same run. A run that has ended never changes
 * again, so an answer that arrives late cannot bring it back.
 */
export function latestRun(known: Run | undefined, next: Run): Run {
  return known && known.finished_at !== null && next.finished_at === null ? known : next
}

/** The part of the server that a run belongs to, for the filter of the activity. */
export type RunArea = 'apps' | 'platform' | 'security'

const areas: Partial<Record<string, RunArea>> = {
  'stack.apply': 'apps',
  'container.restart': 'apps',
  'image.update': 'apps',
  'security.scan': 'security',
  'updates.apply': 'security',
}

/** Scans and patches belong to security, stacks and containers to the apps, and the rest to the platform. */
export function runArea(kind: string): RunArea {
  return areas[kind] ?? 'platform'
}
