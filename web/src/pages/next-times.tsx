import { timestampMs } from '@bufbuild/protobuf/wkt'
import { roughly } from '../ui/format'
import { nodeTime } from '../ui/node-time'
import { Section } from '../ui/parts'
import { TimeAhead } from '../ui/time-lane'
import type { TimeDraft } from './job-draft'
import { usePreview } from './use-automation'

const ahead = 48 * 3_600_000

/** When a job starts with what somebody has chosen, before they save it. */
export function NextTimes({ value, timeZone }: { value: TimeDraft; timeZone: string }) {
  const { data, dataUpdatedAt: now } = usePreview(value)
  const time = nodeTime(timeZone)
  if (value.kind === 'hand') return <Section title="When it runs">It waits until somebody presses Run.</Section>
  if (!data) return null
  const { text, starts, nextTime } = data
  const sentence = `${text}.${nextTime ? ` First ${time.next(nextTime)}, in ${roughly(timestampMs(nextTime) - now)}.` : ''}`
  return (
    <Section title="When it runs" note={nextTime && 'The next 48 hours'}>
      {nextTime && <TimeAhead from={now} to={now + ahead} time={time} starts={starts.map(timestampMs)} label={`It starts ${starts.length === 1 ? 'once' : `${starts.length} times`} in the next 48 hours.`} />}
      <p className="text-bone-2">{sentence}</p>
    </Section>
  )
}
