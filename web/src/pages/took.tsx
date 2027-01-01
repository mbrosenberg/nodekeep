import { type Timestamp, timestampMs } from '@bufbuild/protobuf/wkt'
import { duration } from '../ui/format'
import { useNow } from '../ui/use-now'

/** How long something has taken, so far if it has no end yet. A component of its own, because it changes each second. */
export function Took({ from, to }: { from?: Timestamp; to?: Timestamp }) {
  const now = useNow(to !== undefined)
  return from ? duration(Math.max(0, (to ? timestampMs(to) : now) - timestampMs(from))) : ''
}
