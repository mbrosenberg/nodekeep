import type { Run } from '../gen/nodekeep/v1/change_pb'
import { Button } from './action'
import { Countdown } from './countdown'
import { useRunControl } from './run-control'

interface TrialProps {
  run: Run
  /** Whether the node does not answer now, so that nobody hears the answer. */
  lost?: boolean
}

/** How a change that is on trial stays, or goes back. */
export function TrialButtons({ run, lost }: TrialProps) {
  const { cancel, keep } = useRunControl()
  return (
    <>
      <Button word="Keep" kind="filled" disabled={lost} onClick={() => keep(run.id)} />
      <Button word="Undo" label={`Undo ${run.title}`} disabled={lost} onClick={() => cancel(run.id)} />
    </>
  )
}

/** Asks whether everything still works. named says of what, where nothing else does. */
export function TrialQuestion({ named, ...trial }: TrialProps & { named?: boolean }) {
  const { title, trial: asked } = trial.run
  if (!asked) return null
  return (
    <div role="group" aria-label={asked.question} className="flex flex-1 flex-wrap items-center gap-x-4 gap-y-3">
      <p className="type-sentence min-w-0 flex-1 basis-44 break-words">
        {named && <span className="type-small text-bone-3 block">{title}</span>}
        {asked.question} {asked.endTime && <>It goes back in <Countdown to={asked.endTime} />.</>}
      </p>
      <div className="flex gap-2">
        <TrialButtons {...trial} />
      </div>
    </div>
  )
}
