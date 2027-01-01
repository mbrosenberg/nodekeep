import type { Run } from '../gen/nodekeep/v1/change_pb'
import { RunStatus } from '../gen/nodekeep/v1/change_pb'
import { stepOf } from '../runs'

/** How far a run is: one piece for each step. Nobody knows how long a step takes, so nothing in it slides. */
export function StepScale({ run, className = '', small }: { run: Run; className?: string; small?: boolean }) {
  const { steps, status } = run
  if (steps.length < 2) return null
  const now = status === RunStatus.RUNNING ? stepOf(run) : status === RunStatus.SUCCEEDED ? steps.length + 1 : 0
  return (
    <span aria-hidden="true" className={`${small ? 'inline-flex flex-none items-center' : 'flex'} h-[3px] gap-1 ${className}`}>
      {steps.map((_, index) => (
        <span key={index} className={`h-[3px] transition-colors duration-200 ease-linear motion-reduce:transition-none ${small ? 'w-3' : 'flex-1'} ${index + 1 < now ? 'bg-bone-2' : index + 1 === now ? 'bg-ice' : 'bg-rule-2'}`} />
      ))}
    </span>
  )
}
