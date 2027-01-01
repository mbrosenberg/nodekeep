import { useRouterState } from '@tanstack/react-router'
import type { WaitingRun } from '../gen/nodekeep/v1/session_pb'
import { ButtonLink } from './action'
import { Note } from './parts'

/** Leads to a run that goes back by itself unless the user agrees to it. */
export function Waiting({ run }: { run?: WaitingRun }) {
  const pathname = useRouterState({ select: (state) => state.location.pathname })
  if (!run || pathname === `/runs/${run.id}`) return null
  return (
    <Note mark="look" title={`“${run.title}” waits for you`} action={<ButtonLink word="Continue" to="/runs/$id" params={{ id: run.id }} />}>
      It goes back by itself unless you agree to it.
    </Note>
  )
}
