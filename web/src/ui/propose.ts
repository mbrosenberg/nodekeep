import { useMutation } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { api, type Change, messageOf } from '../api'
import { useAsk } from './ask-context'
import { useNotice } from './notice-context'

/** Makes a change at once, and shows its run. It only asks before what nothing can take back. */
export function usePropose() {
  const navigate = useNavigate()
  const notice = useNotice()
  const ask = useAsk()
  return useMutation({
    mutationFn: async (change: Change) => {
      const { plan } = await api.planChange({ change: { change } })
      if (!plan) throw new Error('There is no plan')
      if (plan.final && !(await ask(plan))) return
      const { run } = await api.applyPlan({ planId: plan.id, agreed: plan.final })
      return navigate({ to: '/runs/$id', params: { id: run?.id ?? '' } })
    },
    onError: (error) => notice(messageOf(error)),
  })
}
