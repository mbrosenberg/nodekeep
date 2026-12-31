import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@tanstack/react-query'
import { type AnyRouter, type LinkProps, useRouter } from '@tanstack/react-router'
import { api, type Change, follow, isFinal, messageOf } from '../api'
import { type Plan, type PlanChangeRequestSchema, type Run, RunStatus } from '../gen/nodekeep/v1/change_pb'
import { useAsk } from './ask-context'
import { forgetSaved, isSavedBy, moveSaved } from './draft'
import { useNotice } from './notice-context'
import { type Then, useLeave, type Way, wayTo } from './way-back'

type Request = MessageInitShape<typeof PlanChangeRequestSchema>

/** Plans something and applies it. agrees decides about what nothing can take back. Returns the ID of the run, if there is one. */
export async function start(request: Request, agrees: (plan: Plan) => Promise<boolean>) {
  const { plan } = await api.planChange(request)
  if (!plan) throw new Error('There is no plan')
  if (plan.final && !(await agrees(plan))) return
  const { run } = await api.applyPlan({ planId: plan.id, agreed: plan.final })
  if (!run) throw new Error('There is no run')
  return run.id
}

/** Waits until a run has ended or enough has happened, also over a lost connection. */
export async function waitFor(id: string, enough: (run: Run) => boolean) {
  const abort = new AbortController()
  let last: Run | undefined
  let problem: unknown
  await follow(abort.signal, async () => {
    let heard = false
    try {
      for await (const { run } of api.streamRun({ runId: id }, { signal: abort.signal })) {
        heard = true
        last = run ?? last
        if (last && (last.status !== RunStatus.RUNNING || enough(last))) abort.abort()
        if (abort.signal.aborted) break
      }
    } catch (error) {
      if (isFinal(error)) {
        problem = error
        abort.abort()
      }
    }
    return heard
  })
  if (problem) throw problem
  return last
}

/** Forgets what is in a form once its run has saved it, also if nobody watches the run. */
async function forgetOnceSaved(id: string) {
  // Nobody may come back to the form any more.
  const run = await waitFor(id, () => !isSavedBy(id)).catch(() => undefined)
  if (run?.status === RunStatus.SUCCEEDED) forgetSaved(id)
}

/** Plans something, applies it, and shows its run. way is where the run leads once it has succeeded. */
function useRuns<T>(request: (chosen: T) => Request, wayOf: (router: AnyRouter) => Way | undefined, savedBy?: (run: string, chosen: T) => void) {
  const router = useRouter()
  const notice = useNotice()
  const ask = useAsk()
  return useMutation({
    mutationFn: async (chosen: T) => {
      const from = router.state.location
      const way = wayOf(router)
      const id = await start(request(chosen), ask)
      if (id === undefined) return
      savedBy?.(id, chosen)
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

/**
 * Makes a change at once, and shows its run. It only asks before what nothing can take back.
 * The page of the run leads back to this one. then names another page for a run that has succeeded.
 * A form passes its savedBy, to begin with what is saved after that.
 */
export const usePropose = (then?: Then, savedBy?: (run: string) => void) => useRuns((change: Change) => ({ change: { change } }), (router) => then && wayTo(router, then), savedBy)

/** Tries the change of a failed run again, from the page of that run. A form behind it waits for the new run. */
export const useRetry = () =>
  useRuns(
    (run: string) => ({ retryRunId: run }),
    (router) => router.history.location.state.way,
    (next, run) => moveSaved(run, next),
  )

/** What a form needs. Once it is saved or canceled, it leads to where it was opened from, or to its parent. */
export const useForm = (parent: LinkProps, savedBy: (run: string) => void) => ({ propose: usePropose({ leave: parent }, savedBy), cancel: useLeave(parent) })
