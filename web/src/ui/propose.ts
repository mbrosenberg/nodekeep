import { useMutation } from '@tanstack/react-query'
import { type LinkProps, useRouter } from '@tanstack/react-router'
import { api, type Change, messageOf } from '../api'
import { useAsk } from './ask-context'
import { useNotice } from './notice-context'

/**
 * Makes a change at once, and shows its run. It only asks before what nothing can take back.
 * The page of the run leads back to this one. then names another page for a run that has succeeded.
 */
export function usePropose(then?: LinkProps) {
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
