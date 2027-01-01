import type { GetMessagesResponse } from '../gen/nodekeep/v1/message_pb'
import { useDraft } from '../ui/draft'
import { TextField } from '../ui/form'
import { when } from '../ui/format'
import { LoadInPanel, PanelForm } from '../ui/panel-form'
import { Note } from '../ui/parts'
import { useForm } from '../ui/propose'
import { useMessages } from './use-messages'

/** Asks for the address of a service that notices when this node is down. */
export function SignOfLife() {
  return (
    <LoadInPanel title="Sign of life" next={{ to: '/settings' }} from={useMessages()}>
      {(messages) => <SignOfLifeForm key={messages.settings?.signOfLifeAddress} messages={messages} />}
    </LoadInPanel>
  )
}

function SignOfLifeForm({ messages: { settings, signOfLifeProblem, signOfLifeProblemTime } }: { messages: GetMessagesResponse }) {
  const saved = settings?.signOfLifeAddress ?? ''
  const { draft, change, savedBy, failed } = useDraft('sign of life', { address: saved })
  const form = useForm({ to: '/settings' }, { savedBy, failed })
  const address = draft.address.trim()
  const { pushAddress, emailTo, muted } = settings ?? {}
  const save = () => form.propose.mutate({ case: 'setMessages', value: { settings: { pushAddress, emailTo, muted, signOfLifeAddress: address } } })
  return (
    <PanelForm title="Sign of life" form={form} disabled={!address && !saved} onSubmit={save}>
      <p className="type-sentence text-bone-2">
        If the whole node is down, it cannot send a message. A service somewhere else can, such as Healthchecks.io or Uptime Kuma. Nodekeep calls its address every 5 minutes, and the service tells you when the calls stop.
      </p>
      {signOfLifeProblem && signOfLifeProblemTime && (
        <Note mark="look" title={`This has not worked since ${when(signOfLifeProblemTime)}`}>
          {signOfLifeProblem} Nodekeep goes on trying.
        </Note>
      )}
      <TextField title="Address of the service" value={draft.address} onChange={(address) => change({ address })} hint={`${saved ? 'Leave it empty to turn this off. ' : ''}Whoever knows the address can give a sign of life too.`} />
    </PanelForm>
  )
}
