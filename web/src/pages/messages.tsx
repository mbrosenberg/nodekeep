import type { FormEvent } from 'react'
import type { GetMessagesResponse } from '../gen/nodekeep/v1/message_pb'
import { Button, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, TextField, Toggle } from '../ui/form'
import { when } from '../ui/format'
import { Item, Rows, Load, Note, Page, Section } from '../ui/parts'
import { useForm } from '../ui/propose'
import { goesAnywhere, useMessages } from './use-messages'

export function MessagesPage() {
  return (
    <Load from={useMessages()}>
      {(messages) => (
        <Page
          title="Messages"
          path={[{ title: 'Settings', link: { to: '/settings' } }]}
          actions={messages.settings && goesAnywhere(messages.settings) && <ChangeButton word="Turn off" subject="messages" change={{ case: 'setMessages', value: { settings: { signOfLifeAddress: messages.settings.signOfLifeAddress } } }} then={{ leave: { to: '/settings' } }} />}
        >
          <MessagesForm key={JSON.stringify(messages.settings)} messages={messages} />
        </Page>
      )}
    </Load>
  )
}

function MessagesForm({ messages: { settings, kinds, hasPushToken, hasMailServer, freePushAddress, signOfLifeProblem, signOfLifeProblemTime } }: { messages: GetMessagesResponse }) {
  const { draft, change, savedBy } = useDraft('messages', {
    push: Boolean(settings?.pushAddress) || !(settings?.emailTo || settings?.signOfLifeAddress),
    address: settings?.pushAddress || freePushAddress,
    token: '',
    byEmail: Boolean(settings?.emailTo),
    emailTo: settings?.emailTo ?? '',
    muted: settings?.muted ?? [],
    sign: settings?.signOfLifeAddress ?? '',
  })
  const { push, address, token, byEmail, emailTo, muted, sign } = draft
  const { propose } = useForm({ to: '/settings' }, { savedBy })

  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({
      case: 'setMessages',
      value: { settings: { pushAddress: push ? address : '', emailTo: byEmail ? emailTo : '', muted, signOfLifeAddress: sign }, pushToken: push ? token : '' },
    })
  }
  return (
    <form onSubmit={save} className="flex max-w-3xl flex-col gap-6">
      <Section title="Phone">
        <Rows>
          <Toggle title="Push messages" text="With the free app ntfy, or with a server of your own that speaks its protocol." checked={push} onChange={(push) => change({ push })} />
        </Rows>
        {push && (
          <Fields>
            <TextField title="Address" value={address} onChange={(address) => change({ address })} required hint="Subscribe to this address in the app. Whoever knows it can read the messages." />
            <TextField title="Token" secret value={token} onChange={(token) => change({ token })} hint={hasPushToken ? 'Leave it empty to keep the one of today.' : 'Only if the topic is protected'} />
          </Fields>
        )}
      </Section>
      <Section title="Email">
        {hasMailServer ? (
          <Rows>
            <Toggle title="Emails" text="Through the mail server that you have entered under Settings, Email." checked={byEmail} onChange={(byEmail) => change({ byEmail })} />
          </Rows>
        ) : (
          <Item title="There is no mail server" action={<ButtonLink word="Add mail server" to="/settings/mail-server" />}>
            Nodekeep needs one to send emails.
          </Item>
        )}
        {byEmail && (
          <Fields>
            <TextField title="To" value={emailTo} onChange={(emailTo) => change({ emailTo })} required placeholder="alex@example.com" />
          </Fields>
        )}
      </Section>
      <Section title="About">
        <Rows>
          {kinds.map(({ name, title, text }) => (
            <Toggle key={name} title={title} text={text} checked={!muted.includes(name)} onChange={(wanted) => change({ muted: wanted ? muted.filter((other) => other !== name) : [...muted, name] })} />
          ))}
        </Rows>
      </Section>
      <Section title="Sign of life">
        <p className="type-sentence text-bone-2">
          If the whole node is down, it cannot send a message. A service somewhere else can, such as Healthchecks.io or Uptime Kuma. Nodekeep calls its address every 5 minutes, and the service tells you when the calls stop.
        </p>
        {signOfLifeProblem && signOfLifeProblemTime && (
          <Note mark="look" title={`This has not worked since ${when(signOfLifeProblemTime)}`}>
            {signOfLifeProblem} Nodekeep goes on trying.
          </Note>
        )}
        <TextField title="Address of the service" value={sign} onChange={(sign) => change({ sign })} hint="Leave it empty for no sign of life. Whoever knows the address can give one too." />
      </Section>
      <Button word="Save" submit className="self-start" disabled={propose.isPending || !(push || byEmail || sign || settings?.signOfLifeAddress)} />
    </form>
  )
}
