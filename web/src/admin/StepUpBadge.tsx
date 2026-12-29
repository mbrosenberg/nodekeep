import { Pill } from '../components/ui'
import { useSecondsUntil } from '../lib/stepUp'

/** How long changes are possible without another step-up. Use validUntil as its key as well. */
export function StepUpBadge({ validUntil }: { validUntil?: string }) {
  const seconds = useSecondsUntil(validUntil)
  if (seconds === 0) return <Pill tone="muted">Step-up required for changes</Pill>
  return (
    <Pill tone="ok">
      Step-up active · {Math.floor(seconds / 60)}:{String(seconds % 60).padStart(2, '0')}
    </Pill>
  )
}
