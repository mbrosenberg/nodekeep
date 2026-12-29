import { useEffect, useRef, useState } from 'react'
import { demoStepUp, errorMessage, get } from '../api/client'
import { Modal } from '../components/Modal'
import { Button, Notice } from '../components/ui'
import { useAccount } from '../lib/account'
import { STEP_UP_CHANNEL, STEP_UP_RESULT_PATH, type StepUpRequest, type StepUpResultMessage } from '../lib/stepUp'

const FAILED = 'Your identity was not confirmed. Try again with the passkey of the account you are signed in with.'

function minutes(seconds: number): string {
  const count = Math.max(1, Math.round(seconds / 60))
  return count === 1 ? 'minute' : `${count} minutes`
}

/**
 * Asks the user to confirm their identity. The identity provider opens in
 * another window, so that this page keeps what the user has entered: secrets
 * must not be stored anywhere in the browser to survive a redirect.
 */
export function StepUpModal({ request: { cause, settle } }: { request: StepUpRequest }) {
  const demo = useAccount().user.authentication.method === 'demo'
  const [state, setState] = useState<'idle' | 'waiting' | 'blocked'>('idle')
  const [failure, setFailure] = useState<string>()
  const popup = useRef<Window>(null)

  useEffect(() => {
    if (state !== 'waiting') return
    const channel = new BroadcastChannel(STEP_UP_CHANNEL)
    channel.onmessage = ({ data }: MessageEvent<StepUpResultMessage>) => {
      popup.current?.close()
      if (data.confirmed) return settle(true)
      setFailure(FAILED)
      setState('idle')
    }
    // In case the message gets lost, for example because the browser keeps the
    // windows apart, look at the session when the user returns.
    const controller = new AbortController()
    const check = () => {
      get('/api/v1/me', controller.signal).then(
        (user) => !controller.signal.aborted && user.step_up_valid_until && settle(true),
        () => undefined,
      )
    }
    window.addEventListener('focus', check)
    return () => {
      channel.close()
      controller.abort()
      window.removeEventListener('focus', check)
    }
  }, [state, settle])

  const confirm = async () => {
    setFailure(undefined)
    if (demo) {
      setState('waiting')
      try {
        await demoStepUp()
        settle(true)
      } catch (error) {
        setFailure(errorMessage(error))
        setState('idle')
      }
      return
    }
    popup.current?.close()
    popup.current = window.open(`${cause.url}?return_to=${encodeURIComponent(STEP_UP_RESULT_PATH)}`, '_blank', 'popup,width=520,height=720')
    if (!popup.current) return setState('blocked')
    // The provider must not be able to navigate this page.
    popup.current.opener = null
    setState('waiting')
  }

  // A window that stays open could still activate the step-up.
  const cancel = () => {
    popup.current?.close()
    settle(false)
  }

  const waiting = state === 'waiting'
  return (
    <Modal
      title="Confirm it’s you"
      icon="lock"
      onClose={cancel}
      footer={
        <>
          <Button onClick={cancel}>Cancel</Button>
          <Button kind="primary" disabled={demo && waiting} onClick={() => void confirm()}>
            {demo ? 'Simulate passkey' : waiting ? 'Open the window again' : 'Confirm with passkey'}
          </Button>
        </>
      }
    >
      {failure && <Notice tone="fail">{failure}</Notice>}
      <p>
        Changing secrets requires that you have confirmed your identity within the last {minutes(cause.windowSeconds)}. This way, an unlocked screen or a
        stolen session is not enough.
      </p>
      {demo ? (
        <p>In a real installation, your identity provider now asks for your passkey. The demo only pretends to.</p>
      ) : waiting ? (
        <p role="status">Waiting for you to sign in with your passkey in the other window…</p>
      ) : (
        <p>Your identity provider opens in another window. After that, Nodekeep continues by itself.</p>
      )}
      {state === 'blocked' && (
        <Notice tone="warn">
          Your browser has blocked the window. Permit it and try again, or{' '}
          <a href={`${cause.url}?return_to=${encodeURIComponent(window.location.pathname)}`} className="font-semibold text-mint hover:underline">
            continue in this window
          </a>
          . In that case, this page forgets what you have entered.
        </Notice>
      )}
    </Modal>
  )
}
