import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { useSearch } from '@tanstack/react-router'
import { api, useCall } from '../api'
import type { Sample } from '../gen/nodekeep/v1/container_pb'
import { Filters } from '../ui/action'
import { Chart } from '../ui/chart'
import { bytes, clock, when } from '../ui/format'
import { Load, Section } from '../ui/parts'
import { useShow } from '../ui/way-back'
import { type Span, spans } from './usage-span'

const pointsOf = (samples: Sample[], value: (sample: Sample) => number) =>
  samples.filter((sample): sample is Sample & { time: Timestamp } => sample.time !== undefined).map((sample) => ({ time: sample.time, value: value(sample) }))

/** What a container, or the node without a name, has used in the last time. */
export function Usage({ container = '', limit }: { container?: string; limit?: bigint }) {
  const { days }: Span = useSearch({ strict: false })
  const show = useShow<Span>()
  const samples = useCall(['samples', container, days], (signal) => api.listSamples({ container, days }, { signal }), { every: 60 })
  const at = days ? when : clock
  return (
    <Section title="Load" actions={<Filters filters={spans.map(({ title }) => title)} chosen={spans.findIndex((span) => span.days === days)} onChoose={(index) => show({ days: spans[index]?.days })} />}>
      <Load from={samples}>
        {({ samples }) => (
          <div className="grid gap-5 md:grid-cols-2">
            <Chart title={container ? 'CPU, of one core' : 'CPU'} points={pointsOf(samples, (sample) => sample.cpuPercent)} format={(value) => `${value.toFixed(1)} %`} at={at} />
            <Chart title="Memory" points={pointsOf(samples, (sample) => Number(sample.memoryBytes))} format={bytes} limit={limit ? Number(limit) : undefined} at={at} />
          </div>
        )}
      </Load>
    </Section>
  )
}
