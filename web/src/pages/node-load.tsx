import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { useSearch } from '@tanstack/react-router'
import { useMemo } from 'react'
import { api, Topic, useCall } from '../api'
import { HistoryKind } from '../gen/nodekeep/v1/history_pb'
import type { GetNodeResponse } from '../gen/nodekeep/v1/node_pb'
import { useActivity } from '../runs'
import { bytes, count } from '../ui/format'
import { LevelChart } from '../ui/level-chart'
import { memoryScale, shareScale } from '../ui/level-scale'
import { share } from './load-curves'
import { eventsOfNode } from './load-events'
import { builtIn } from './node-facts'
import { LoadSection } from './usage'
import type { Span } from './usage-span'

const day = 86_400_000

/** In degrees Celsius. A processor slows down by itself before it gets too hot. */
const slow = { value: 80, label: 'slows down' }
const heat = [20, 60, 100].map((value) => ({ value, label: String(value) }))

/** How busy and how warm the node is, and what has happened meanwhile. */
export function NodeLoad({ node }: { node: GetNodeResponse }) {
  const span: Span = useSearch({ strict: false })
  const days = span.days ?? 1
  // Nobody reads more events than that. Over a longer time, only changes matter, and not what each night has.
  const history = useCall(['history', 'node', days], (signal) => api.listHistory({ sinceTime: timestampFromMs(Date.now() - days * day), kind: days > 1 ? HistoryKind.CHANGE : undefined, pageSize: 200 }, { signal }), { topics: [Topic.RUNS] })
  const { running } = useActivity()
  const events = useMemo(() => eventsOfNode(history.data?.entries ?? [], running, days), [history.data, running, days])
  const limit = builtIn(node.memoryBytes)
  return (
    <LoadSection every={10} note="Read every 10 seconds">
      {({ cpu, memory, temperature }, times) => (
        <>
          <LevelChart title="CPU" unit={`of ${count(node.cpuCount, 'core')}`} points={cpu} format={share} scale={shareScale(0)} events={events} {...times} />
          <LevelChart title="Memory" unit={`of ${bytes(limit)}`} points={memory} format={bytes} scale={memoryScale(0, limit)} {...times} />
          {/* Not every node has a sensor. */}
          {temperature.length > 0 && <LevelChart title="Temperature" points={temperature} format={(value) => `${Math.round(value)} °C`} scale={heat} limit={slow} {...times} />}
        </>
      )}
    </LoadSection>
  )
}
