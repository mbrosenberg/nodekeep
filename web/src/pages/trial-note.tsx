import { Countdown } from '../ui/countdown'
import { Note } from '../ui/parts'
import { TrialButtons } from '../ui/trial'
import { useWatchedRun } from '../watch-run'

/** A change that goes back by itself, for a page without the panel. */
export function TrialNote({ id }: { id: string }) {
  const { run, lost } = useWatchedRun(id)
  if (!run?.trial) return null
  const { question, endTime } = run.trial
  return (
    <Note mark="look" title={question} action={<TrialButtons run={run} lost={lost} />}>
      {run.title}. {endTime && <>It goes back in <Countdown to={endTime} />.</>}
    </Note>
  )
}
