import { useMutation } from '@tanstack/react-query'
import { Outlet } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { api, messageOf } from '../api'
import type { ListRepositoriesResponse } from '../gen/nodekeep/v1/app_pb'
import type { GetEmailResponse } from '../gen/nodekeep/v1/email_pb'
import type { GetMessagesResponse } from '../gen/nodekeep/v1/message_pb'
import { Button, ButtonLink } from '../ui/action'
import { asStart, count, when } from '../ui/format'
import { Ledger, LedgerLine } from '../ui/ledger'
import { useNotice } from '../ui/notice-context'
import { type Loaded, Page } from '../ui/parts'
import { saveFile } from '../ui/save-file'
import { useEmail } from './use-email'
import { useGitHubAccount } from './use-github'
import { goesAnywhere, useMessages } from './use-messages'
import { useSession } from './use-session'

/** What is set for Nodekeep itself, one line for each. */
export function SettingsPage() {
  const messages = useMessages()
  const email = useEmail()
  const github = useGitHubAccount()
  return (
    <Page title="Settings" text="For Nodekeep itself. What belongs to an app, the node or the network is set there.">
      <div className="border-rule-2 border-y">
        <Ledger label="Settings">
          <LoadLine title="Messages" from={messages}>
            {(messages) => <Messages messages={messages} />}
          </LoadLine>
          <LoadLine title="Email" from={email}>
            {(email) => <Email email={email} />}
          </LoadLine>
          <LoadLine title="GitHub" from={github} waiting="Nodekeep asks GitHub.">
            {(access) => <GitHub access={access} />}
          </LoadLine>
          <LoadLine title="Sign of life" from={messages}>
            {(messages) => <SignOfLife messages={messages} />}
          </LoadLine>
          <Configuration />
        </Ledger>
      </div>
      <Outlet />
    </Page>
  )
}

interface LoadLineProps<T> {
  title: string
  from: Loaded<T>
  waiting?: string
  children: (data: T) => ReactNode
}

/** A line that waits only for what it says itself. What belongs to the others can fail, or take a while. */
function LoadLine<T>({ title, from: { data, error, refetch }, waiting = 'Nodekeep looks how this is set.', children }: LoadLineProps<T>) {
  if (data !== undefined) return children(data)
  if (!error) {
    return (
      <LedgerLine mark="waits" title={title}>
        {waiting}
      </LedgerLine>
    )
  }
  return (
    <LedgerLine mark="look" title={title} action={<Button word="Try again" label={`Try again to load ${title}`} onClick={() => refetch()} />}>
      {messageOf(error)}
    </LedgerLine>
  )
}

function Messages({ messages: { settings, problem, problemTime } }: { messages: GetMessagesResponse }) {
  const link = { to: '/settings/messages' } as const
  if (!settings || !goesAnywhere(settings)) {
    return (
      <LedgerLine mark="off" title="Messages" link={link} action={<ButtonLink word="Turn on" label="Turn on messages" {...link} />}>
        Off. Nodekeep can tell you on your phone or by email when something does not work.
      </LedgerLine>
    )
  }
  const ways = [settings.pushAddress && 'push messages to your phone', settings.emailTo && `email to ${settings.emailTo}`].filter(Boolean).join(', and ')
  return (
    <LedgerLine mark={problem ? 'look' : 'good'} title="Messages" link={link} action={<ButtonLink word="Change" label="Change messages" {...link} />}>
      {problem ? `A message has not arrived${problemTime ? ` ${when(problemTime)}` : ''}. ${problem}` : `On. ${asStart(ways)}.`}
    </LedgerLine>
  )
}

function Email({ email: { server, apps, problem } }: { email: GetEmailResponse }) {
  const link = { to: '/settings/email' } as const
  if (!server) {
    return (
      <LedgerLine mark="off" title="Email" link={link} action={<ButtonLink word="Add mail server" to="/settings/mail-server" />}>
        Off. With a mail server, Nodekeep sends its messages by email, and apps can send invitations or reset a password.
      </LedgerLine>
    )
  }
  const senders = apps.filter(({ on }) => on).length
  return (
    <LedgerLine mark={problem ? 'look' : 'good'} title="Email" link={link} action={<ButtonLink word="Change" label="Change email" {...link} />}>
      {problem ? (
        `Apps cannot send emails now. ${problem}`
      ) : (
        <>
          The mail server <span className="type-mono">{server.host}</span> sends as {server.from}. {senders === 0 ? 'No app' : count(senders, 'app')} may use it.
        </>
      )}
    </LedgerLine>
  )
}

function GitHub({ access: { connected, imagesConnected, login, problem } }: { access: ListRepositoriesResponse }) {
  const link = { to: '/settings/github', resetScroll: false } as const
  const change = <ButtonLink word="Change" label="Change the connection with GitHub" {...link} />
  if (problem) {
    return (
      <LedgerLine mark="look" title="GitHub" link={link} action={change}>
        {problem}
      </LedgerLine>
    )
  }
  if (!connected && !imagesConnected) {
    return (
      <LedgerLine mark="off" title="GitHub" link={link} action={<ButtonLink word="Connect GitHub" {...link} />}>
        Not connected. What is public needs no token.
      </LedgerLine>
    )
  }
  return (
    <LedgerLine mark="good" title="GitHub" link={link} action={change}>
      Connected
      {login && (
        <>
          {' '}
          as <span className="type-mono">{login}</span>
        </>
      )}
      . Nodekeep reads your private {[connected && 'repositories', imagesConnected && 'images'].filter(Boolean).join(' and ')}.
    </LedgerLine>
  )
}

function SignOfLife({ messages: { settings, signOfLifeProblem, signOfLifeProblemTime } }: { messages: GetMessagesResponse }) {
  const node = useSession().data?.node?.name ?? 'this node'
  const link = { to: '/settings/sign-of-life', resetScroll: false } as const
  if (!settings?.signOfLifeAddress) {
    return (
      <LedgerLine mark="off" title="Sign of life" link={link} action={<ButtonLink word="Turn on" label="Turn on the sign of life" {...link} />}>
        Off. Nodekeep can call an address every 5 minutes, so that a service elsewhere notices when {node} is down.
      </LedgerLine>
    )
  }
  return (
    <LedgerLine mark={signOfLifeProblem ? 'look' : 'good'} title="Sign of life" link={link} action={<ButtonLink word="Change" label="Change the sign of life" {...link} />}>
      {signOfLifeProblem ? `It has not worked${signOfLifeProblemTime ? ` since ${when(signOfLifeProblemTime)}` : ''}. ${signOfLifeProblem}` : `Calls an address every 5 minutes, so that a service elsewhere notices when ${node} is down.`}
    </LedgerLine>
  )
}

/** There to read and to compare. Another node gets all of it from a backup. */
function Configuration() {
  const notice = useNotice()
  const download = useMutation({
    mutationFn: () => api.exportSettings({}),
    onSuccess: ({ content }) => saveFile('nodekeep.yaml', content),
    onError: (error) => notice(messageOf(error)),
  })
  return (
    <LedgerLine mark="none" title="Configuration" action={<Button word="Download" label="Download all settings" busy={download.isPending} onClick={() => download.mutate()} />}>
      All settings in one file to read: apps, addresses, rules, jobs, and people, without secrets. To move to another node, restore a backup.
    </LedgerLine>
  )
}
