import { useMutation } from '@tanstack/react-query'
import { type LinkProps, useRouter } from '@tanstack/react-router'
import { api, type Change, messageOf } from '../api'
import { useAsk } from './ask-context'
import { useNotice } from './notice-context'
import { type Then, useLeave } from './way-back'

/**
 * Makes a change at once, and shows its run. It only asks before what nothing can take back.
 * The page of the run leads back to this one. then names another page for a run that has succeeded.
 */
export function usePropose(then?: Then) {
  const router = useRouter()
  const notice = useNotice()
  const ask = useAsk()
  return useMutation({
    mutationFn: async (change: Change) => {
      const { plan } = await api.planChange({ change: { change } })
      if (!plan) throw new Error('There is no plan')
      if (plan.final && !(await ask(plan))) return
      const { run } = await api.applyPlan({ planId: plan.id, agreed: plan.final })
      // A run that starts on the page of another one leads back to where that one was started.
      const replace = router.state.location.pathname.startsWith('/runs/')
      return router.navigate({ to: '/runs/$id', params: { id: run?.id ?? '' }, state: { then }, replace })
    },
    onError: (error) => notice(messageOf(error)),
  })
}

/** What a form needs. Once it is saved or canceled, it leads to where it was opened from, or to its parent. */
export const useForm = (parent: LinkProps) => ({ propose: usePropose({ page: parent, leave: true }), cancel: useLeave(parent) })
