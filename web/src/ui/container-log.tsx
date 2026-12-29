import { timestampMs } from '@bufbuild/protobuf/wkt'
import { useEffect, useState } from 'react'
import { api } from '../api'
import type { LogEntry } from '../gen/nodekeep/v1/container_pb'
import { Log, type LogLine } from './log'

const tail = 500
const most = 5000

const lineOf = (entry: LogEntry, several: boolean): LogLine => ({
  time: entry.time,
  source: several ? entry.container : undefined,
  text: entry.text,
  level: entry.problem ? 'problem' : undefined,
})

/** What containers write, as they write it. */
export function ContainerLog({ name, containers }: { name: string; containers: string[] }) {
  const [entries, setEntries] = useState<LogEntry[]>([])
  const key = containers.join(' ')
  useEffect(() => {
    const abort = new AbortController()
    const follow = async () => {
      while (!abort.signal.aborted) {
        try {
          // A new connection begins with old lines again.
          let received: LogEntry[] = []
          for await (const response of api.streamLogs({ containers: key.split(' '), tail }, { signal: abort.signal })) {
            received = [...received, ...response.entries].slice(-most)
            setEntries(received)
          }
        } catch {
          // Try again below.
        }
        await new Promise((done) => setTimeout(done, 2000))
      }
    }
    if (key) void follow()
    return () => abort.abort()
  }, [key])
  // Each container sends its old lines on its own.
  const sorted = containers.length > 1 ? [...entries].sort((a, b) => (a.time && b.time ? timestampMs(a.time) - timestampMs(b.time) : 0)) : entries
  return <Log name={name} lines={sorted.map((entry) => lineOf(entry, containers.length > 1))} live />
}
