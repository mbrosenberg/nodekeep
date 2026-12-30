import { type Timestamp, timestampMs } from '@bufbuild/protobuf/wkt'
import { useSearch } from '@tanstack/react-router'
import { api, useCall } from '../api'
import type { Sample } from '../gen/nodekeep/v1/container_pb'
import { Filters } from '../ui/action'
import { Chart } from '../ui/chart'
import { bytes, clock, shortDay, when } from '../ui/format'
import { Load, Section } from '../ui/parts'
import { useShow } from '../ui/way-back'
import { type Span, spans } from './usage-span'

const pointsOf = (samples: Sample[], value: (sample: Sample) => number) =>
  samples.filter((sample): sample is Sample & { time: Timestamp } => sample.time !== undefined).map((sample) => ({ time: sample.time, value: value(sample) }))

/** Over more than a day, the time says less than the day. Nodekeep may have measured for a shorter time than chosen. */
const endsOf = ([first]: Sample[], until: number) => (first?.time && until - timestampMs(first.time) > 25 * 3_600_000 ? shortDay : clock)

/** What containers have used together in the last time, or the node without any. */
export function Usage({ containers, limit }: { containers?: string[]; limit?: bigint }) {
  const { days }: Span = useSearch({ strict: false })
  const show = useShow<Span>()
  const loaded = useCall(['samples', containers, days], (signal) => api.listSamples({ containers, days }, { signal }), { every: 60 })
  return (
    <Section title="Load" actions={<Filters filters={spans.map(({ title }) => title)} chosen={spans.findIndex((span) => span.days === days)} onChoose={(index) => show({ days: spans[index]?.days })} />}>
      <Load from={loaded}>
        {({ samples }) => {
          const times = { until: loaded.dataUpdatedAt, at: when, ends: endsOf(samples, loaded.dataUpdatedAt) }
          return (
            <div className="grid gap-5 md:grid-cols-2">
              <Chart title={containers ? 'CPU, of one core' : 'CPU'} points={pointsOf(samples, (sample) => sample.cpuPercent)} format={(value) => `${value.toFixed(1)} %`} {...times} />
              <Chart title="Memory" points={pointsOf(samples, (sample) => Number(sample.memoryBytes))} format={bytes} limit={limit ? Number(limit) : undefined} {...times} />
            </div>
          )
        }}
      </Load>
    </Section>
  )
}
