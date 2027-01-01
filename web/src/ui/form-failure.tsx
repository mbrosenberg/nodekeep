import type { Run } from '../gen/nodekeep/v1/change_pb'
import { LinkButton } from './action'
import { usePanel } from './panel-state'
import { Note } from './parts'

/** Why the last Save of a form did not work. The form keeps what somebody has entered. */
export function FormFailure({ failed, pending }: { failed?: Run; pending: boolean }) {
  const { show } = usePanel()
  if (!failed || pending) return null
  return (
    <Note title="This did not work" action={<LinkButton onClick={() => show(failed.id)}>Show what happened</LinkButton>}>
      {failed.summary}
    </Note>
  )
}
