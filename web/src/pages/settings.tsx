import { useMutation } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { api, messageOf } from '../api'
import type { GetEmailResponse } from '../gen/nodekeep/v1/email_pb'
import type { GetMessagesResponse } from '../gen/nodekeep/v1/message_pb'
import type { GetReleaseResponse } from '../gen/nodekeep/v1/release_pb'
import { Button, ButtonLink, ChangeButton } from '../ui/action'
import { count, when } from '../ui/format'
import { useNotice } from '../ui/notice-context'
import { Facts, Item, Load, Note, Page, Section, Status } from '../ui/parts'
import { saveFile } from '../ui/save-file'
import { GitHubSettings } from './github'
import { useEmail } from './use-email'
import { useRelease } from './use-session'
import { goesAnywhere, useMessages } from './use-messages'

export function SettingsPage() {
  return (
    <Page title="Settings">
      <Section title="Nodekeep">
        <Load from={useRelease()}>{(release) => <Release release={release} />}</Load>
      </Section>
      <Load from={useMessages()}>{(messages) => <Messages messages={messages} />}</Load>
      <Section title="Email">
        <Load from={useEmail()}>{(email) => <Email email={email} />}</Load>
      </Section>
      <Section id="github" title="GitHub">
        <GitHubSettings />
      </Section>
      <Section title="Configuration">
        <Export />
      </Section>
    </Page>
  )
}

function Release({ release: { version, newer, checkTime } }: { release: GetReleaseResponse }) {
  const notice = useNotice()
  const check = useMutation({ mutationFn: () => api.findRelease({}), onError: (error) => notice(messageOf(error)) })
  return (
    <Item title={`Version ${version}`} action={<Button word="Check" label="Check for a new version" disabled={check.isPending} onClick={() => check.mutate()} />}>
      {newer ? `Version ${newer} is there.` : checkTime ? 'This is the newest version.' : 'Nodekeep has not found out yet whether there is a newer one.'} It looks for one every hour{checkTime && `, last ${when(checkTime)}`}.
    </Item>
  )
}

function Messages({ messages: { settings, kinds, problem, problemTime, signOfLifeProblem } }: { messages: GetMessagesResponse }) {
  const on = settings && goesAnywhere(settings)
  if (!on && !settings?.signOfLifeAddress) {
    return (
      <Section title="Messages">
        <Item title="Off" action={<ButtonLink word="Turn on" label="Turn on messages" to="/settings/messages" />}>
          Nodekeep can tell you on your phone or by email when something does not work, or when there is a patch for a vulnerability.
        </Item>
      </Section>
    )
  }
  const wanted = kinds.filter(({ name }) => !settings.muted.includes(name))
  return (
    <Section
      title="Messages"
      actions={
        <>
          {on && <ChangeButton word="Test" subject="messages" change={{ case: 'sendMessage', value: { title: 'A test', text: 'Messages from Nodekeep arrive here.' } }} />}
          <ButtonLink word="Change" label="Change messages" to="/settings/messages" />
        </>
      }
    >
      {problem && (
        <Note mark="look" title={`A message has not arrived${problemTime ? ` ${when(problemTime)}` : ''}`}>
          {problem}
        </Note>
      )}
      <Facts
        facts={[
          ...(settings.pushAddress ? [['Phone', settings.pushAddress] as [string, ReactNode]] : []),
          ...(settings.emailTo ? [['Email', settings.emailTo] as [string, ReactNode]] : []),
          on ? ['About', wanted.length > 0 ? wanted.map(({ title }) => title).join(', ') : 'Only what your playbooks send'] : ['Phone and email', 'Off'],
          ...(settings.signOfLifeAddress ? [['Sign of life', signOfLifeProblem ? <Status mark="look">Does not work</Status> : settings.signOfLifeAddress] as [string, ReactNode]] : []),
        ]}
      />
    </Section>
  )
}

function Email({ email: { server, apps } }: { email: GetEmailResponse }) {
  if (!server) {
    return (
      <Item title="No mail server" action={<ButtonLink word="Add mail server" to="/settings/mail-server" />}>
        With one, Nodekeep sends its messages by email, and apps can send invitations or reset a password.
      </Item>
    )
  }
  const senders = apps.filter(({ on }) => on)
  return (
    <Item title={server.host} action={<ButtonLink word="Show" label="Show the mail server and its apps" to="/settings/email" />}>
      {senders.length === 0 ? 'No app may send emails.' : `${count(senders.length, 'app')} may send emails.`}
    </Item>
  )
}

function Export() {
  const notice = useNotice()
  const download = useMutation({
    mutationFn: () => api.exportSettings({}),
    onSuccess: ({ content }) => saveFile('nodekeep.yaml', content),
    onError: (error) => notice(messageOf(error)),
  })
  return (
    <Item title="All settings in one file" action={<Button word="Download" label="Download all settings" disabled={download.isPending} onClick={() => download.mutate()} />}>
      Apps, addresses, rules, jobs, and people, without secrets. It is there to read and to compare. To move to another node, restore a backup.
    </Item>
  )
}
