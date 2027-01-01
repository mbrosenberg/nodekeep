import { useSearch } from '@tanstack/react-router'
import { type ReactNode, useMemo } from 'react'
import { Filters } from '../ui/action'
import { bytes } from '../ui/format'
import { LevelChart, LevelCharts, type LevelEvent } from '../ui/level-chart'
import { memoryScale, shareScale } from '../ui/level-scale'
import { Load, Section } from '../ui/parts'
import { useShow } from '../ui/way-back'
import { type Curves, curvesOf, highestOf, share } from './load-curves'
import { type Span, spans } from './usage-span'
import { useSamples } from './use-samples'

const day = 86_400_000

interface LoadSectionProps {
  /** Without any, it is about the node. */
  containers?: string[]
  /** How many seconds the numbers stay. */
  every?: number
  note?: ReactNode
  /** The charts for what was measured between two times, in milliseconds. */
  children: (curves: Curves, times: { from: number; to: number }) => ReactNode
}

/** How busy something has been, in as many days as somebody has chosen. */
export function LoadSection({ containers, every, note, children }: LoadSectionProps) {
  const { days }: Span = useSearch({ strict: false })
  const show = useShow<Span>()
  const loaded = useSamples(containers, days, every)
  const samples = loaded.data?.samples
  const curves = useMemo(() => samples && curvesOf(samples), [samples])
  const to = loaded.dataUpdatedAt
  return (
    <Section
      title="Load"
      note={note && <span className="max-md:hidden">{note}</span>}
      actions={<Filters label="Time" filters={spans} chosen={spans.findIndex((span) => span.days === days)} onChoose={(index) => show({ days: spans[index]?.days })} />}
    >
      <Load from={{ ...loaded, data: curves }} waiting={<div className="plate h-[347px]" />}>
        {(curves) => <LevelCharts>{children(curves, { from: to - (days ?? 1) * day, to })}</LevelCharts>}
      </Load>
    </Section>
  )
}

interface UsageProps {
  containers: string[]
  /** How much memory there is for all of them. */
  limit?: bigint
  note?: ReactNode
  /** What can be a reason for the load. */
  events?: readonly LevelEvent[]
  /** What has begun anew, so that its memory is empty again. */
  starts?: readonly LevelEvent[]
}

/** What containers have used together in the last time. */
export function Usage({ containers, limit, note, events, starts }: UsageProps) {
  const limited = Number(limit ?? 0)
  return (
    <LoadSection containers={containers} note={note}>
      {({ cpu, memory }, times) => (
        <>
          <LevelChart title="CPU" unit="of one core" points={cpu} format={share} scale={shareScale(highestOf(cpu))} events={events} {...times} />
          <LevelChart title="Memory" unit={limit ? `of ${bytes(limit)}` : undefined} points={memory} format={bytes} scale={memoryScale(highestOf(memory), limited)} limit={limit ? { value: limited, label: 'limit' } : undefined} events={starts} {...times} />
        </>
      )}
    </LoadSection>
  )
}
