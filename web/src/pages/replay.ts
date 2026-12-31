import { durationMs } from '@bufbuild/protobuf/wkt'
import type { RecordingEvent } from '../gen/nodekeep/v1/terminal_pb'

/** Where nothing happened for longer, somebody only thought. */
const longestPause = 1_000

/** How long to wait before each event, in milliseconds. */
export const pauses = (events: RecordingEvent[]) => {
  const times = events.map(({ offset }) => (offset ? durationMs(offset) : 0))
  return times.map((time, index) => Math.min(longestPause, Math.max(0, time - (times[index - 1] ?? 0))))
}
