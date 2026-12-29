import { timestampMs } from '@bufbuild/protobuf/wkt'
import { useEffect, useMemo, useState } from 'react'
import { api, follow } from '../api'
import { Log, type LogLine } from './log'

const tail = 500
const most = 5000

/** What containers write, as they write it. */
export function ContainerLog({ name, containers }: { name: string; containers: string[] }) {
  const [lines, setLines] = useState<LogLine[]>([])
  const key = containers.join(' ')
  useEffect(() => {
    const names = key.split(' ').filter(Boolean)
    const abort = new AbortController()
    let count = 0
    const once = async () => {
      // A new connection begins with old lines again.
      let received: LogLine[] = []
      try {
        for await (const { entries } of api.streamLogs({ containers: names, tail }, { signal: abort.signal })) {
          const added = entries.map((entry): LogLine => ({
            key: count++,
            time: entry.time,
            source: names.length > 1 ? entry.container : undefined,
            text: entry.text,
            level: entry.problem ? 'problem' : undefined,
          }))
          received = [...received, ...added].slice(-most)
          setLines(received)
        }
      } catch {
        // Try again.
      }
      return received.length > 0
    }
    if (names.length > 0) void follow(abort.signal, once)
    return () => abort.abort()
  }, [key])
  // Each container sends its old lines on its own.
  const several = containers.length > 1
  const sorted = useMemo(() => (several ? lines.toSorted((a, b) => (a.time && b.time ? timestampMs(a.time) - timestampMs(b.time) : 0)) : lines), [lines, several])
  return <Log name={name} lines={sorted} live />
}
