import { useEffect, useRef, useState } from 'react'
import { errorMessage, StepUpRequiredError } from '../api/client'
import { replaceSearchParam } from './router'

/** Where the identity provider returns to, in a window of its own. */
export const STEP_UP_RESULT_PATH = '/step-up'

/** Connects the page that needs a step-up with the window in which it happens. */
export const STEP_UP_CHANNEL = 'nodekeep:step-up'

/** Sends this window to another address. */
export const thisWindow = {
  open(address: string): void {
    window.location.assign(address)
  },
}

export interface StepUpResultMessage {
  confirmed: boolean
}

/** Whether the server reports a failed step-up in the address of the page. */
export function stepUpFailed(): boolean {
  return new URLSearchParams(window.location.search).get('step_up') === 'failed'
}

/**
 * Whether a step-up failed right before the page was opened, and a function that
 * forgets it once the user tries again. Reloading the page does not report it again.
 */
export function useStepUpFailed(): [failed: boolean, forget: () => void] {
  const [failed, setFailed] = useState(stepUpFailed)
  useEffect(() => {
    if (stepUpFailed()) replaceSearchParam('step_up', undefined)
  }, [])
  return [failed, () => setFailed(false)]
}

/** Thrown instead of the result of an action if the user does not confirm their identity. */
export class StepUpCanceledError extends Error {
  constructor() {
    super('The user has canceled the step-up.')
    this.name = 'StepUpCanceledError'
  }
}

export interface StepUpRequest {
  /** Tells one request from the next. Use it as the key of the component that asks the user. */
  id: number
  cause: StepUpRequiredError
  settle: (confirmed: boolean) => void
}

/**
 * Runs actions that may require a step-up. If the server asks for one, request
 * is set until the user has confirmed their identity or canceled. Then the
 * action is repeated, or fails with a StepUpCanceledError.
 */
export function useStepUp() {
  const [request, setRequest] = useState<StepUpRequest>()
  const latest = useRef(0)
  const run = async <T>(action: () => Promise<T>): Promise<T> => {
    for (;;) {
      try {
        return await action()
      } catch (cause) {
        if (!(cause instanceof StepUpRequiredError)) throw cause
        const confirmed = await new Promise<boolean>((settle) => setRequest({ id: ++latest.current, cause, settle }))
        setRequest(undefined)
        if (!confirmed) throw new StepUpCanceledError()
      }
    }
  }
  return { request, run }
}

export type RunWithStepUp = ReturnType<typeof useStepUp>['run']

/**
 * State of a dialog that submits one change with run. It stays busy after a
 * success, because onDone closes it. While it is busy, it must not be closed: the
 * change cannot be taken back, and its result would arrive in another dialog. If
 * the user cancels the step-up, they can submit again. onFailed is called if the
 * server has refused the change.
 */
export function useProtectedChange(run: RunWithStepUp, onFailed: () => void) {
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<string>()
  const submit = async <T>(action: () => Promise<T>, onDone: (result: T) => void) => {
    setFailure(undefined)
    setBusy(true)
    try {
      onDone(await run(action))
    } catch (cause) {
      setBusy(false)
      if (cause instanceof StepUpCanceledError) return
      setFailure(errorMessage(cause))
      onFailed()
    }
  }
  return { busy, failure, setFailure, submit }
}

/**
 * Seconds until a time, updated every second. It is 0 once the time has passed,
 * or without one. Mount the component with the time as its key.
 */
export function useSecondsUntil(time: string | undefined): number {
  const [now, setNow] = useState(() => Date.now())
  const end = time === undefined ? 0 : Date.parse(time)
  useEffect(() => {
    if (end <= Date.now()) return
    const timer = window.setInterval(() => {
      setNow(Date.now())
      if (end <= Date.now()) window.clearInterval(timer)
    }, 1_000)
    return () => window.clearInterval(timer)
  }, [end])
  return Math.max(0, Math.ceil((end - now) / 1_000))
}
