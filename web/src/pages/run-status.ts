import { RunStatus } from '../gen/nodekeep/v1/change_pb'
import type { MarkKind } from '../ui/mark'

export const runStatuses: Record<RunStatus, { mark: MarkKind; text: string }> = {
  [RunStatus.UNSPECIFIED]: { mark: 'none', text: 'unknown' },
  [RunStatus.RUNNING]: { mark: 'running', text: 'running' },
  [RunStatus.SUCCEEDED]: { mark: 'good', text: 'succeeded' },
  [RunStatus.FAILED]: { mark: 'wrong', text: 'failed' },
  [RunStatus.CANCELED]: { mark: 'off', text: 'canceled' },
}
