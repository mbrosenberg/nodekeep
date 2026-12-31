import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { Recording } from '../gen/nodekeep/v1/terminal_pb'
import { roughly } from '../ui/format'
import { useNow } from '../ui/use-now'

/** For how long somebody had the terminal. */
export function Length({ recording: { startTime, endTime } }: { recording: Recording }) {
  const now = useNow(endTime !== undefined)
  if (!startTime) return null
  return `${roughly((endTime ? timestampMs(endTime) : now) - timestampMs(startTime))}${endTime ? '' : ', still on'}`
}
