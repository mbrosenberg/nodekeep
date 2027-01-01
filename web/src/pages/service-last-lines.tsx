import { api, Topic, useCall } from '../api'
import type { LogEntry } from '../gen/nodekeep/v1/container_pb'
import { clockWithSeconds } from '../ui/format'

/** So many lines say why something has failed. The log has the others. */
const tail = 6

/** Reads the last lines of a service, and does not wait for more. */
async function lastLinesOf(service: string, signal: AbortSignal) {
  const abort = new AbortController()
  signal.addEventListener('abort', () => abort.abort(), { once: true })
  const entries: LogEntry[] = []
  for await (const response of api.streamLogs({ node: true, service, tail }, { signal: abort.signal })) {
    entries.push(...response.entries)
    if (response.past) break
  }
  abort.abort()
  return entries
}

/** What a service has written last, for one that has failed. */
export function ServiceLastLines({ name }: { name: string }) {
  const { data: entries } = useCall(['last-lines', name], (signal) => lastLinesOf(name, signal), { topics: [Topic.NODE] })
  if (!entries || entries.length === 0) return null
  return (
    <ol aria-label={`Last lines of ${name}`} className="plate type-mono-small overflow-x-auto px-4 py-2.5">
      {entries.map(({ time, text }, index) => (
        <li key={index} className="break-words whitespace-pre-wrap">
          {time && <span className="text-bone-3 mr-4">{clockWithSeconds(time)}</span>}
          {text}
        </li>
      ))}
    </ol>
  )
}
