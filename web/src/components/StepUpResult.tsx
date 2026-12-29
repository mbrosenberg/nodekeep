import { useEffect, useState } from 'react'
import { STEP_UP_CHANNEL, stepUpFailed, type StepUpResultMessage } from '../lib/stepUp'
import { Screen } from './Screen'

/** Tells the page that needs the step-up how it ended, and closes the window. */
export function StepUpResult() {
  const [failed] = useState(stepUpFailed)
  useEffect(() => {
    const channel = new BroadcastChannel(STEP_UP_CHANNEL)
    channel.postMessage({ confirmed: !failed } satisfies StepUpResultMessage)
    channel.close()
    // Browsers ignore this if the window was not opened by a page.
    window.close()
  }, [failed])
  return (
    <Screen title={failed ? 'Your identity was not confirmed' : 'Identity confirmed'}>
      <p className="text-muted">You can close this window and return to Nodekeep.</p>
    </Screen>
  )
}
