import type { Run } from '../api/client'
import type { Tone } from './tones'

export const runTones: Record<Run['status'], Tone> = { running: 'info', succeeded: 'ok', failed: 'fail', canceled: 'muted' }

export const runStatuses: Record<Run['status'], string> = {
  running: 'Running',
  succeeded: 'Succeeded',
  failed: 'Failed',
  canceled: 'Canceled',
}

export const runKinds: Record<string, string> = {
  'git.sync': 'Git sync',
  'stack.apply': 'Stack apply',
  'container.restart': 'Container restart',
}

/**
 * The later of two states of the same run. A run that has ended never changes
 * again, so an answer that arrives late cannot bring it back.
 */
export function latestRun(known: Run | undefined, next: Run): Run {
  return known && known.finished_at !== null && next.finished_at === null ? known : next
}
