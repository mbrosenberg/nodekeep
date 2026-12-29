import { RunStatus } from '../gen/nodekeep/v1/change_pb'
import type { Tone } from '../ui/parts'

export const runStatuses: Record<RunStatus, { tone: Tone; text: string }> = {
  [RunStatus.UNSPECIFIED]: { tone: 'muted', text: 'unknown' },
  [RunStatus.RUNNING]: { tone: 'running', text: 'running' },
  [RunStatus.SUCCEEDED]: { tone: 'good', text: 'succeeded' },
  [RunStatus.FAILED]: { tone: 'critical', text: 'failed' },
  [RunStatus.CANCELED]: { tone: 'muted', text: 'canceled' },
}
