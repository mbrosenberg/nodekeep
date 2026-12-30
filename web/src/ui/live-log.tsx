import { timestampMs } from '@bufbuild/protobuf/wkt'
import { useEffect, useMemo, useState } from 'react'
import { api, follow } from '../api'
import { Log, type LogLine } from './log'

const tail = 500
const most = 5000

interface Source {
  containers?: string[]
  /** The log of the node itself, or that of one of its services. */
  node?: boolean
  service?: string
}

/** What containers or services write, as they write it. */
export function LiveLog({ name, from }: { name: string; from: Source }) {
  const [lines, setLines] = useState<LogLine[]>([])
  const key = JSON.stringify(from)
  const { containers = [], node, service } = from
  const several = containers.length > 1
  const named = several || (node && !service)
  useEffect(() => {
    const source = JSON.parse(key) as Source
    const abort = new AbortController()
    let count = 0
    const once = async () => {
      // A new connection begins with old lines again.
      let received: LogLine[] = []
      try {
        for await (const { entries } of api.streamLogs({ ...source, tail }, { signal: abort.signal })) {
          const added = entries.map((entry): LogLine => ({
            key: count++,
            time: entry.time,
            source: named ? entry.source : undefined,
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
    if (source.node || source.containers?.length) void follow(abort.signal, once)
    return () => abort.abort()
  }, [key, named])
  // Each container sends its old lines on its own.
  const sorted = useMemo(() => (several ? lines.toSorted((a, b) => (a.time && b.time ? timestampMs(a.time) - timestampMs(b.time) : 0)) : lines), [lines, several])
  return <Log name={name} lines={sorted} live />
}
