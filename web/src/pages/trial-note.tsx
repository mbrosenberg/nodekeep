import { api, messageOf } from '../api'
import { Button } from '../ui/action'
import { Countdown } from '../ui/countdown'
import { useNotice } from '../ui/notice-context'
import { Note } from '../ui/parts'
import { useWatchedRun } from '../watch-run'

/** A change that goes back by itself, for a page without the panel. */
export function TrialNote({ id }: { id: string }) {
  const { run } = useWatchedRun(id)
  const notice = useNotice()
  const fail = (error: unknown) => notice(messageOf(error))
  if (!run?.trial) return null
  const { question, endTime } = run.trial
  return (
    <Note
      mark="look"
      title={question}
      action={
        <>
          <Button word="Keep" kind="filled" onClick={() => void api.keepRun({ runId: id }).catch(fail)} />
          <Button word="Undo" label={`Undo ${run.title}`} onClick={() => void api.cancelRun({ runId: id }).catch(fail)} />
        </>
      }
    >
      {run.title}. {endTime && <>It goes back in <Countdown to={endTime} />.</>}
    </Note>
  )
}
