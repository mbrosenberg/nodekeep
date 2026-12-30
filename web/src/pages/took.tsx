import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { Run } from '../gen/nodekeep/v1/change_pb'
import { duration } from '../ui/format'
import { useNow } from '../ui/use-now'

/** How long a run has taken so far. A component of its own, because it changes each second. */
export function Took({ run }: { run: Run }) {
  const { startTime, endTime } = run
  const now = useNow(endTime !== undefined)
  return startTime ? duration((endTime ? timestampMs(endTime) : now) - timestampMs(startTime)) : ''
}
