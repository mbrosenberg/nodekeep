import { Pill } from '../components/ui'
import { useSecondsUntil } from '../lib/stepUp'

function Countdown({ until }: { until?: string }) {
  const seconds = useSecondsUntil(until)
  if (seconds === 0) return null
  return (
    <Pill tone="ok" icon="lock">
      Step-up active · {Math.floor(seconds / 60)}:{String(seconds % 60).padStart(2, '0')}
    </Pill>
  )
}

/**
 * How long changes are possible without another step-up. It shows nothing
 * otherwise: the lock on a button says that it asks for one.
 */
export function StepUpBadge({ validUntil }: { validUntil?: string }) {
  // The clock starts again with each new time.
  return <Countdown key={validUntil} until={validUntil} />
}
