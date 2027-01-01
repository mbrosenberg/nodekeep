import { type Email, EmailResult } from '../gen/nodekeep/v1/email_pb'
import { when } from '../ui/format'
import { Status } from '../ui/parts'

const words: Record<EmailResult, string> = {
  [EmailResult.UNSPECIFIED]: '',
  [EmailResult.SENDING]: 'on its way',
  [EmailResult.HANDED_OVER]: 'handed over',
  [EmailResult.FAILED]: 'not sent',
  [EmailResult.LIMITED]: 'over the limit',
  [EmailResult.UNKNOWN]: 'not confirmed',
}

/** Whether the mail server has an email of an app. Nobody knows what happens to it after that. */
export function EmailOutcome({ email: { time, result, problem }, withTime }: { email: Email; withTime?: boolean }) {
  const bad = result === EmailResult.FAILED || result === EmailResult.LIMITED
  return (
    <>
      {withTime && time && `${when(time)}, `}
      {bad ? <Status mark="wrong">{words[result]}</Status> : words[result]}
      {problem && <span className="second-line max-w-md break-words">{problem}</span>}
    </>
  )
}
