import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { Sample } from '../gen/nodekeep/v1/container_pb'
import type { At } from '../ui/day-layout'

/** The curve of a value over the time. It has no point where nobody has measured that value. */
const pointsOf = (samples: readonly Sample[], value: (sample: Sample) => number | undefined): At[] =>
  samples.flatMap((sample) => {
    const measured = value(sample)
    return sample.time && measured !== undefined ? [[timestampMs(sample.time), measured] as const] : []
  })

/** What the pictures of a load show. */
export const curvesOf = (samples: readonly Sample[]) => ({
  cpu: pointsOf(samples, ({ cpuPercent }) => cpuPercent),
  memory: pointsOf(samples, ({ memoryBytes }) => Number(memoryBytes)),
  temperature: pointsOf(samples, ({ temperatureCelsius }) => temperatureCelsius),
})

export type Curves = ReturnType<typeof curvesOf>

export const highestOf = (points: readonly At[]) => points.reduce((highest, [, value]) => Math.max(highest, value), 0)

/** Writes a part of a core, or of all of them. */
export const share = (value: number) => `${value > 0 && value < 1 ? value.toFixed(1) : Math.round(value)} %`
