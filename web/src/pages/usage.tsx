import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { api, useCall } from '../api'
import type { Sample } from '../gen/nodekeep/v1/container_pb'
import { Chart } from '../ui/chart'
import { bytes } from '../ui/format'
import { Load } from '../ui/parts'

const pointsOf = (samples: Sample[], value: (sample: Sample) => number) =>
  samples.filter((sample): sample is Sample & { time: Timestamp } => sample.time !== undefined).map((sample) => ({ time: sample.time, value: value(sample) }))

/** What a container, or the node without a name, has used in the last hours. */
export function Usage({ container = '', limit }: { container?: string; limit?: bigint }) {
  const samples = useCall(['samples', container], (signal) => api.listSamples({ container }, { signal }), { every: 60 })
  return (
    <Load from={samples}>
      {({ samples }) => (
        <div className="grid gap-5 md:grid-cols-2">
          <Chart title={container ? 'CPU, of one core' : 'CPU'} points={pointsOf(samples, (sample) => sample.cpuPercent)} format={(value) => `${value.toFixed(1)} %`} />
          <Chart title="Memory" points={pointsOf(samples, (sample) => Number(sample.memoryBytes))} format={bytes} limit={limit ? Number(limit) : undefined} />
        </div>
      )}
    </Load>
  )
}
