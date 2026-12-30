import { create } from '@bufbuild/protobuf'
import { type FormEvent, useState } from 'react'
import { EmailServerSchema, type GetMessagesResponse } from '../gen/nodekeep/v1/message_pb'
import { Button, ChangeButton } from '../ui/action'
import { Fields, TextField, Toggle } from '../ui/form'
import { Lines, Load, Page, Section } from '../ui/parts'
import { useForm } from '../ui/propose'
import { goesAnywhere, useMessages } from './use-messages'

export function MessagesPage() {
  return (
    <Load from={useMessages()}>
      {(messages) => (
        <Page
          title="Messages"
          path={[{ title: 'Settings', link: { to: '/settings' } }]}
          actions={messages.settings && goesAnywhere(messages.settings) && <ChangeButton word="Turn off" subject="messages" change={{ case: 'setMessages', value: {} }} then={{ page: { to: '/settings' }, leave: true }} />}
        >
          <MessagesForm key={JSON.stringify(messages.settings)} messages={messages} />
        </Page>
      )}
    </Load>
  )
}

function MessagesForm({ messages: { settings, kinds, hasPushToken, hasEmailPassword, freePushAddress } }: { messages: GetMessagesResponse }) {
  const [push, setPush] = useState(Boolean(settings?.pushAddress) || !settings?.email)
  const [address, setAddress] = useState(settings?.pushAddress || freePushAddress)
  const [token, setToken] = useState('')
  const [byEmail, setByEmail] = useState(Boolean(settings?.email))
  const [email, setEmail] = useState(settings?.email ?? create(EmailServerSchema, { port: 465 }))
  const [password, setPassword] = useState('')
  const [muted, setMuted] = useState(settings?.muted ?? [])
  const { propose } = useForm({ to: '/settings' })

  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({
      case: 'setMessages',
      value: { settings: { pushAddress: push ? address : '', email: byEmail ? email : undefined, muted }, pushToken: push ? token : '', emailPassword: byEmail ? password : '' },
    })
  }
  const kept = 'Leave it empty to keep the one of today.'
  return (
    <form onSubmit={save} className="flex max-w-3xl flex-col gap-6">
      <Section title="Phone">
        <Lines>
          <Toggle title="Push messages" text="With the free app ntfy, or with a server of your own that speaks its protocol." checked={push} onChange={setPush} />
        </Lines>
        {push && (
          <Fields>
            <TextField title="Address" value={address} onChange={setAddress} required hint="Subscribe to this address in the app. Whoever knows it can read the messages." />
            <TextField title="Token" secret value={token} onChange={setToken} hint={hasPushToken ? kept : 'Only if the topic is protected'} />
          </Fields>
        )}
      </Section>
      <Section title="Email">
        <Lines>
          <Toggle title="Emails" text="Through a mail server at which you have an account." checked={byEmail} onChange={setByEmail} />
        </Lines>
        {byEmail && (
          <Fields>
            <TextField title="To" value={email.to} onChange={(to) => setEmail({ ...email, to })} required placeholder="alex@example.com" />
            <TextField title="From" value={email.from} onChange={(from) => setEmail({ ...email, from })} required placeholder="node@example.com" />
            <TextField title="Mail server" value={email.host} onChange={(host) => setEmail({ ...email, host })} required placeholder="smtp.example.com" />
            <TextField title="Port" value={String(email.port || '')} onChange={(port) => setEmail({ ...email, port: Number(port.replace(/\D/g, '')) })} numeric required hint="465, or 587 for STARTTLS" />
            <TextField title="User" value={email.user} onChange={(user) => setEmail({ ...email, user })} hint="Empty if the server asks for none" />
            <TextField title="Password" secret value={password} onChange={setPassword} hint={hasEmailPassword ? kept : 'OpenBao keeps it.'} />
          </Fields>
        )}
      </Section>
      <Section title="About">
        <Lines>
          {kinds.map(({ name, title, text }) => (
            <Toggle key={name} title={title} text={text} checked={!muted.includes(name)} onChange={(wanted) => setMuted(wanted ? muted.filter((other) => other !== name) : [...muted, name])} />
          ))}
        </Lines>
      </Section>
      <Button word="Save" submit className="self-start" disabled={propose.isPending || (!push && !byEmail)} />
    </form>
  )
}
