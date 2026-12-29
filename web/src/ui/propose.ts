import { useMutation } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { api, type Change, messageOf } from '../api'
import { useNotice } from './notice-context'

/** Plans a change, and shows the plan. What only looks at things starts at once. */
export function usePropose() {
  const navigate = useNavigate()
  const notice = useNotice()
  return useMutation({
    mutationFn: async (change: Change) => {
      const { plan } = await api.planChange({ change: { change } })
      if (!plan) throw new Error('There is no plan')
      if (plan.needsPasskey) return navigate({ to: '/plans/$id', params: { id: plan.id } })
      const { run } = await api.applyPlan({ planId: plan.id })
      return navigate({ to: '/runs/$id', params: { id: run?.id ?? '' } })
    },
    onError: (error) => notice(messageOf(error)),
  })
}
