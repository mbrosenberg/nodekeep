import { api, messageOf } from '../api'
import { useNotice } from './notice-context'

/** Ends a run, or agrees to one that is on trial. */
export function useRunControl() {
  const notice = useNotice()
  const tell = (error: unknown) => notice(messageOf(error))
  return {
    cancel: (runId: string) => void api.cancelRun({ runId }).catch(tell),
    keep: (runId: string) => void api.keepRun({ runId }).catch(tell),
  }
}
