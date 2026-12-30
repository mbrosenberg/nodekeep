import { create } from '@bufbuild/protobuf'
import type { FormEvent } from 'react'
import { EmailServerSchema, type GetMessagesResponse } from '../gen/nodekeep/v1/message_pb'
import { Button, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, TextField, Toggle } from '../ui/form'
import { when } from '../ui/format'
import { Lines, Load, Note, Page, Section } from '../ui/parts'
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

function MessagesForm({ messages: { settings, kinds, hasPushToken, hasEmailPassword, freePushAddress, signOfLifeProblem, signOfLifeProblemTime } }: { messages: GetMessagesResponse }) {
  const { draft, change, savedBy } = useDraft('messages', {
    push: Boolean(settings?.pushAddress) || !(settings?.email || settings?.signOfLifeAddress),
    address: settings?.pushAddress || freePushAddress,
    token: '',
    byEmail: Boolean(settings?.email),
    email: settings?.email ?? create(EmailServerSchema, { port: 465 }),
    password: '',
    muted: settings?.muted ?? [],
    sign: settings?.signOfLifeAddress ?? '',
  })
  const { push, address, token, byEmail, email, password, muted, sign } = draft
  const changeEmail = (part: Partial<typeof email>) => change({ email: { ...email, ...part } })
  const { propose } = useForm({ to: '/settings' }, savedBy)

  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({
      case: 'setMessages',
      value: { settings: { pushAddress: push ? address : '', email: byEmail ? email : undefined, muted, signOfLifeAddress: sign }, pushToken: push ? token : '', emailPassword: byEmail ? password : '' },
    })
  }
  const kept = 'Leave it empty to keep the one of today.'
  return (
    <form onSubmit={save} className="flex max-w-3xl flex-col gap-6">
      <Section title="Phone">
        <Lines>
          <Toggle title="Push messages" text="With the free app ntfy, or with a server of your own that speaks its protocol." checked={push} onChange={(push) => change({ push })} />
        </Lines>
        {push && (
          <Fields>
            <TextField title="Address" value={address} onChange={(address) => change({ address })} required hint="Subscribe to this address in the app. Whoever knows it can read the messages." />
            <TextField title="Token" secret value={token} onChange={(token) => change({ token })} hint={hasPushToken ? kept : 'Only if the topic is protected'} />
          </Fields>
        )}
      </Section>
      <Section title="Email">
        <Lines>
          <Toggle title="Emails" text="Through a mail server at which you have an account." checked={byEmail} onChange={(byEmail) => change({ byEmail })} />
        </Lines>
        {byEmail && (
          <Fields>
            <TextField title="To" value={email.to} onChange={(to) => changeEmail({ to })} required placeholder="alex@example.com" />
            <TextField title="From" value={email.from} onChange={(from) => changeEmail({ from })} required placeholder="node@example.com" />
            <TextField title="Mail server" value={email.host} onChange={(host) => changeEmail({ host })} required placeholder="smtp.example.com" />
            <TextField title="Port" value={String(email.port || '')} onChange={(port) => changeEmail({ port: Number(port.replace(/\D/g, '')) })} numeric required hint="465, or 587 for STARTTLS" />
            <TextField title="User" value={email.user} onChange={(user) => changeEmail({ user })} hint="Empty if the server asks for none" />
            <TextField title="Password" secret value={password} onChange={(password) => change({ password })} hint={hasEmailPassword ? kept : 'OpenBao keeps it.'} />
          </Fields>
        )}
      </Section>
      <Section title="About">
        <Lines>
          {kinds.map(({ name, title, text }) => (
            <Toggle key={name} title={title} text={text} checked={!muted.includes(name)} onChange={(wanted) => change({ muted: wanted ? muted.filter((other) => other !== name) : [...muted, name] })} />
          ))}
        </Lines>
      </Section>
      <Section title="Sign of life">
        <p className="text-muted font-sans">
          If the whole node is down, it cannot send a message. A service somewhere else can, such as Healthchecks.io or Uptime Kuma. Nodekeep calls its address every 5 minutes, and the service tells you when the calls stop.
        </p>
        {signOfLifeProblem && signOfLifeProblemTime && (
          <Note tone="high" title={`This has not worked since ${when(signOfLifeProblemTime)}`}>
            {signOfLifeProblem} Nodekeep goes on trying.
          </Note>
        )}
        <TextField title="Address of the service" value={sign} onChange={(sign) => change({ sign })} hint="Leave it empty for no sign of life. Whoever knows the address can give one too." />
      </Section>
      <Button word="Save" submit className="self-start" disabled={propose.isPending || !(push || byEmail || sign || settings?.signOfLifeAddress)} />
    </form>
  )
}
