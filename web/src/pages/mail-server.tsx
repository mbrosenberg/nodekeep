import type { FormEvent } from 'react'
import type { GetEmailResponse } from '../gen/nodekeep/v1/email_pb'
import { ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, SaveOrCancel, TextField, Toggle } from '../ui/form'
import { Rows, Load, Page } from '../ui/parts'
import { useForm } from '../ui/propose'
import { useEmail } from './use-email'
import { useNetwork } from './use-network'

export function MailServerPage() {
  const path = [
    { title: 'Settings', link: { to: '/settings' as const } },
    { title: 'Email', link: { to: '/settings/email' as const } },
  ]
  return (
    <Load from={useEmail()} page={{ title: 'Mail server', path }}>
      {(email) => (
        <Page
          title="Mail server"
          text="An account at a mail server that sends emails for you. Nodekeep sends an email for a test before it saves the settings."
          path={path}
          actions={email.server && <ChangeButton word="Remove" subject="the mail server" change={{ case: 'setAppEmail', value: { part: { case: 'server', value: {} } } }} then={{ leave: { to: '/settings/email' } }} />}
        >
          <MailServerForm key={JSON.stringify(email.server)} email={email} />
        </Page>
      )}
    </Load>
  )
}

function MailServerForm({ email: { server } }: { email: GetEmailResponse }) {
  const { draft, change, savedBy } = useDraft('mail server', {
    host: server?.host ?? '',
    port: String(server?.port || 465),
    user: server?.user ?? '',
    from: server?.from ?? '',
    password: '',
    own: Boolean(server?.appDomain),
    appDomain: server?.appDomain ?? '',
  })
  const { host, port, user, from, password, own, appDomain } = draft
  const { propose, cancel } = useForm({ to: '/settings/email' }, { savedBy })
  const { data: network } = useNetwork()
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'setAppEmail', value: { part: { case: 'server', value: { server: { host, port: Number(port), user, from, appDomain: own ? appDomain : '' }, password: user ? password : '' } } } })
  }
  const kept = server?.user && host.trim() === server.host && user.trim() === server.user
  return (
    <form onSubmit={save} className="flex max-w-3xl flex-col gap-6">
      <Fields>
        <TextField title="Server" value={host} onChange={(host) => change({ host })} required placeholder="smtp.example.com" />
        <TextField title="Port" value={port} onChange={(port) => change({ port: port.replace(/\D/g, '') })} numeric required hint="465, or 587 for STARTTLS" />
        <TextField title="User" value={user} onChange={(user) => change({ user })} hint="Empty if the server asks for none" />
        <TextField title="Password" secret value={password} onChange={(password) => change({ password })} hint={kept ? 'Leave it empty to keep the one of today.' : 'OpenBao keeps it.'} />
        <TextField title="Sender" value={from} onChange={(from) => change({ from })} required placeholder="node@example.com" hint="The address of this account" />
      </Fields>
      <Rows>
        <Toggle
          title="Each app sends from its own address"
          text="Only if the mail server may send from every address of a domain. Otherwise, the apps send from the address above, with their name."
          checked={own}
          onChange={(own) => change({ own, appDomain: appDomain || network?.settings?.domain || '' })}
        />
      </Rows>
      {own && (
        <Fields>
          <TextField title="Domain" value={appDomain} onChange={(appDomain) => change({ appDomain })} required hint={`An app then sends as photos@${appDomain.trim() || 'example.com'}.`} />
        </Fields>
      )}
      <SaveOrCancel cancel={cancel} pending={propose.isPending} />
    </form>
  )
}
