import { useMutation } from '@tanstack/react-query'
import { type LinkProps, useRouter } from '@tanstack/react-router'
import { api, type Change, messageOf } from '../api'
import { useAsk } from './ask-context'
import { useNotice } from './notice-context'
import { type Then, useLeave, wayTo } from './way-back'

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
