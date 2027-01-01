import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { HistoryEntry } from '../gen/nodekeep/v1/history_pb'

/** What an entry keeps while newer ones come above it. */
export const keyOf = ({ time, title, run }: HistoryEntry) => `${time ? timestampMs(time) : ''} ${title} ${run?.id ?? ''}`
