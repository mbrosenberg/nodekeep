import { type Timestamp, timestampMs } from '@bufbuild/protobuf/wkt'
import { duration } from '../ui/format'
import { useNow } from '../ui/use-now'

/** How long something has taken, so far. A component of its own, because it changes each second. */
export function Took({ from }: { from?: Timestamp }) {
  const now = useNow()
  return from ? duration(Math.max(0, now - timestampMs(from))) : ''
}
