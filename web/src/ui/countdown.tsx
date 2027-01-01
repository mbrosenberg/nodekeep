import { type Timestamp, timestampMs } from '@bufbuild/protobuf/wkt'
import { useNow } from './use-now'

/** How long it still takes until a time, such as "0:47". A component of its own, because it changes each second. */
export function Countdown({ to }: { to: Timestamp }) {
  const left = Math.max(0, Math.ceil((timestampMs(to) - useNow()) / 1000))
  return `${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}`
}
