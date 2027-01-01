import type { MessageInitShape } from '@bufbuild/protobuf'
import { ConnectError } from '@connectrpc/connect'
import { useMutation } from '@tanstack/react-query'
import { type AnyRouter, type LinkProps, useRouter } from '@tanstack/react-router'
import { use } from 'react'
import { api, type Change, isSignedOut, messageOf, queries } from '../api'
import { factsOf, showsItself } from '../changes'
import { InTheWaySchema, type Plan, type PlanChangeRequestSchema, type Run, RunStatus } from '../gen/nodekeep/v1/change_pb'
import { hold } from '../newer'
import { addWaiting, endWaiting, hearOfEnd } from '../runs'
import { waitFor } from '../watch-run'
import { forgetSaved, isSavedBy, keepFailure, moveSaved } from './draft'
import { useNotice } from './notice-context'
import { allRuns, hasForm, isPanelOpen, isRunShown, showInPanel } from './panel-state'
import { begin, end, leaveReceipt, SlotContext, waits } from './receipts'
import { goOn, type Then, useLeave } from './way-back'
import type { Word } from './words'

type Request = MessageInitShape<typeof PlanChangeRequestSchema>

/** Somebody does not want to wait any more. */
class Stopped extends Error {}

/**
 * Plans something and applies it. If another run changes the same thing, it waits for the end of
 * that one, and plans anew. onWait hears for which run it waits. Returns the run and its plan.
 */
export async function start(request: Request, onWait?: (blocker: string | undefined) => void): Promise<{ run: Run; plan: Plan }> {
  const key = Math.random()
  try {
    for (;;) {
      const { plan } = await api.planChange(request)
      if (!plan) throw new Error('There is no plan')
      try {
        const { run } = await api.applyPlan({ planId: plan.id })
        if (!run) throw new Error('There is no run')
        onWait?.(undefined)
        return { run, plan }
      } catch (error) {
        const [blocker] = ConnectError.from(error).findDetails(InTheWaySchema)
        if (!blocker) throw error
        onWait?.(blocker.title)
        await new Promise<void>((resolve, reject) => {
          addWaiting({ key, title: plan.title, blocker: blocker.title, stop: () => reject(new Stopped()) })
          waitFor(blocker.runId).then(() => resolve(), reject)
        })
      }
    }
  } finally {
    endWaiting(key)
  }
}

/** Says why something did not work. A session that has ended leads to the sign-in by itself. */
export function useTell() {
  const notice = useNotice()
  return (error: unknown) => void (error instanceof Stopped || isSignedOut(error) || notice(messageOf(error)))
}

/** Where somebody is, so that nobody is led away from a page that they have opened meanwhile. */
const placeOf = (router: AnyRouter) => `${router.state.location.state.__TSR_index} ${router.state.location.pathname}`

/** What comes after a change that has to be tried again, by the run that has failed. */
const afterRetry = new Map<string, { then?: Then; place: string }>()

interface Options<T> {
  /** Where to go once it is done. */
  then?: Then
  /** Hears which run makes the change. */
  savedBy?: (run: string, chosen: T) => void
  word: Word
  /** Whether it takes only a moment, so that the panel stays closed. */
  quick?: (chosen: T) => boolean
  /** Whether the page shows it, so that the panel stays as it is. */
  isHere?: (chosen: T) => boolean
}

/** Makes something at once. The result has the run that was quick, after its end. */
function useRuns<T>(request: (chosen: T) => Request, { then, savedBy, word, quick = () => false, isHere = () => false }: Options<T>) {
  const router = useRouter()
  const tell = useTell()
  const slot = use(SlotContext)
  return useMutation({
    mutationFn: async (chosen: T) => {
      const wanted = request(chosen)
      const before = wanted.retryRunId ? afterRetry.get(wanted.retryRunId) : undefined
      const place = before?.place ?? placeOf(router)
      const isShort = quick(chosen)
      let receipt = isShort ? begin(word, slot) : undefined
      const onWait = (blocker?: string) => {
        if (receipt !== undefined) waits(receipt, blocker)
        else if (blocker) void showInPanel(router, allRuns)
      }
      // Only this page knows that something waits, and where it leads.
      const letGo = hold()
      let started: Awaited<ReturnType<typeof start>>
      try {
        started = await start(wanted, onWait)
      } catch (error) {
        if (receipt !== undefined) end(receipt)
        letGo()
        throw error
      }
      const { run, plan } = started
      savedBy?.(run.id, chosen)
      // A receipt cannot say what somebody should know about what they have entered, or about what
      // nothing brings back.
      const isTold = plan.warnings.length > 0 && (savedBy !== undefined || plan.final)
      if (isTold && receipt !== undefined) {
        end(receipt)
        receipt = undefined
      }
      if (!isHere(chosen) && (!isShort || isTold || isPanelOpen(router))) void showInPanel(router, run.id)
      const over = finish(router, run.id, { then: then ?? before?.then, place, receipt }).finally(letGo)
      // The panel tells how a long one goes on, also to somebody who is on another page by then.
      if (!isShort) return void over.catch(() => undefined)
      return over
    },
    onError: tell,
  })
}

/** Follows a run to its end, and leads to where it makes sense to go on. */
async function finish(router: AnyRouter, id: string, { then, place, receipt }: { then?: Then; place: string; receipt?: number }) {
  let shown = false
  const isHere = () => placeOf(router) === place
  const run = await waitFor(id, ({ hasResult }) => {
    // A link to open or a key to copy is nothing that a receipt could say.
    if (hasResult && !shown) void showInPanel(router, id)
    shown ||= hasResult
    return false
  }).catch((error: unknown) => {
    if (receipt !== undefined) end(receipt)
    throw error
  })
  hearOfEnd(run)
  if (run.status !== RunStatus.SUCCEEDED) {
    if (receipt !== undefined) end(receipt)
    if (then) afterRetry.set(id, { then, place })
    if (run.status === RunStatus.FAILED) {
      keepFailure(run)
      // The form that it should save comes back with the reason. Otherwise the panel opens with it.
      await showInPanel(router, isSavedBy(id) && isHere() && hasForm() ? undefined : id)
    }
    return run
  }
  // The form begins with what is saved, and not with what was there before.
  if (isSavedBy(id)) await queries.invalidateQueries({ type: 'active' }, { cancelRefetch: false })
  if (receipt !== undefined) leaveReceipt(receipt, run, !isHere())
  // The panel goes on to show the run, unless a form in it has just been saved.
  if (then && isHere()) await goOn(router, then, isRunShown(router) && (receipt === undefined || !hasForm()) ? id : undefined)
  // Only now: a form that begins anew before that would take the run for an old one, and close it.
  forgetSaved(id)
  return run
}

/**
 * Makes a change at once, and says how it goes on: at the button if it is quick, or else in the
 * panel. then names the page for after it, if this one makes no sense any more. A form passes its
 * savedBy, to begin with what is saved after that.
 */
export const usePropose = (then?: Then, savedBy?: (run: string) => void, word: Word = 'Save') =>
  useRuns((change: Change) => ({ change: { change } }), { then, savedBy, word, quick: (change) => factsOf(change.case).quick === true, isHere: (change) => showsItself(change.case) })

/** Takes back what a run has done. */
export const useUndo = () => useRuns(({ id }: Run) => ({ change: { change: { case: 'undoRun', value: { runId: id } } } }), { word: 'Undo', quick: ({ change }) => factsOf(change).quick === true })

/** Tries the change of a failed run again. A form behind it waits for the new run. */
export const useRetry = () => useRuns((run: string) => ({ retryRunId: run }), { word: 'Try again', savedBy: (next, run) => moveSaved(run, next) })

/** What a form needs, with what its draft knows. Once it is saved or canceled, it leads to where it was opened from, or to its parent. */
export function useForm(parent: LinkProps, { savedBy, failed }: { savedBy: (run: string) => void; failed?: Run }, word?: Word) {
  const propose = usePropose({ leave: parent }, savedBy, word)
  return { propose, cancel: useLeave(parent), failed }
}
