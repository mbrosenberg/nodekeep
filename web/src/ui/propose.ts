import { useMutation } from '@tanstack/react-query'
import { type LinkProps, useRouter } from '@tanstack/react-router'
import { api, type Change, follow, messageOf } from '../api'
import { RunStatus } from '../gen/nodekeep/v1/change_pb'
import { useAsk } from './ask-context'
import { forgetSaved, isSavedBy } from './draft'
import { useNotice } from './notice-context'
import { type Then, useLeave, wayTo } from './way-back'

/** Forgets what is in a form once its run has saved it, also if nobody watches the run. */
async function forgetOnceSaved(run: string) {
  const abort = new AbortController()
  await follow(abort.signal, async () => {
    let status: RunStatus | undefined
    try {
      for await (const response of api.streamRun({ runId: run }, { signal: abort.signal })) status = response.run?.status ?? status
    } catch {
      // Try again.
    }
    if (status === RunStatus.SUCCEEDED) forgetSaved(run)
    // Nobody can come back to the form any more, or the run has ended.
    if (!isSavedBy(run) || (status !== undefined && status !== RunStatus.RUNNING)) abort.abort()
    return status !== undefined
  })
}

/**
 * Makes a change at once, and shows its run. It only asks before what nothing can take back.
 * The page of the run leads back to this one. then names another page for a run that has succeeded.
 * A form passes its savedBy, to begin with what is saved after that.
 */
export function usePropose(then?: Then, savedBy?: (run: string) => void) {
  const router = useRouter()
  const notice = useNotice()
  const ask = useAsk()
  return useMutation({
    mutationFn: async (change: Change) => {
      const from = router.state.location
      const way = then && wayTo(router, then)
      const { plan } = await api.planChange({ change: { change } })
      if (!plan) throw new Error('There is no plan')
      if (plan.final && !(await ask(plan))) return
      const { run } = await api.applyPlan({ planId: plan.id, agreed: plan.final })
      const id = run?.id ?? ''
      savedBy?.(id)
      if (isSavedBy(id)) void forgetOnceSaved(id)
      const link = { to: '/runs/$id', params: { id } } as const
      // Whoever has gone on in the meantime comes back to there.
      const { pathname, state } = router.state.location
      if (pathname !== from.pathname || state.__TSR_index !== from.state.__TSR_index) return router.navigate(link)
      // A run that starts on the page of another one leads back to where that one was started.
      return router.navigate({ ...link, state: { way }, replace: pathname.startsWith('/runs/') })
    },
    onError: (error) => notice(messageOf(error)),
  })
}

/** What a form needs. Once it is saved or canceled, it leads to where it was opened from, or to its parent. */
export const useForm = (parent: LinkProps, savedBy: (run: string) => void) => ({ propose: usePropose({ leave: parent }, savedBy), cancel: useLeave(parent) })
