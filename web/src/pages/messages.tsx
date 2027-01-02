import type { FormEvent } from 'react'
import type { GetMessagesResponse } from '../gen/nodekeep/v1/message_pb'
import { ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, SaveOrCancel, TextField, Toggle } from '../ui/form'
import { when } from '../ui/format'
import { Item, Rows, Load, Note, Page, Section } from '../ui/parts'
import { useForm } from '../ui/propose'
import { goesAnywhere, useMessages } from './use-messages'

const page = { title: 'Messages', path: [{ title: 'Settings', link: { to: '/settings' as const } }] }

export function MessagesPage() {
  return (
    <Load from={useMessages()} page={page}>
      {(messages) => (
        <Page
          {...page}
          text="Nodekeep tells you when something does not work, or when there is a patch for a vulnerability."
          actions={messages.settings && goesAnywhere(messages.settings) && (
            <>
              <ChangeButton word="Test" subject="messages" change={{ case: 'sendMessage', value: { title: 'A test', text: 'Messages from Nodekeep arrive here.' } }} />
              <ChangeButton word="Turn off" subject="messages" change={{ case: 'setMessages', value: { settings: { signOfLifeAddress: messages.settings.signOfLifeAddress } } }} then={{ leave: { to: '/settings' } }} />
            </>
          )}
        >
          {messages.problem && (
            <Note mark="look" title={`A message has not arrived${messages.problemTime ? ` ${when(messages.problemTime)}` : ''}`}>
              {messages.problem}
            </Note>
          )}
          <MessagesForm key={JSON.stringify(messages.settings)} messages={messages} />
        </Page>
      )}
    </Load>
  )
}

function MessagesForm({ messages: { settings, kinds, hasPushToken, hasMailServer, freePushAddress } }: { messages: GetMessagesResponse }) {
  const { draft, change, savedBy } = useDraft('messages', {
    push: Boolean(settings?.pushAddress) || !settings?.emailTo,
    address: settings?.pushAddress || freePushAddress,
    token: '',
    byEmail: Boolean(settings?.emailTo),
    emailTo: settings?.emailTo ?? '',
    muted: settings?.muted ?? [],
  })
  const { push, address, token, byEmail, emailTo, muted } = draft
  const { propose, cancel } = useForm({ to: '/settings' }, { savedBy })

  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({
      case: 'setMessages',
      value: { settings: { pushAddress: push ? address : '', emailTo: byEmail ? emailTo : '', muted, signOfLifeAddress: settings?.signOfLifeAddress ?? '' }, pushToken: push ? token : '' },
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
      <SaveOrCancel cancel={cancel} pending={propose.isPending} disabled={!(push || byEmail)} />
    </form>
  )
}
