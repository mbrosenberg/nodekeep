import { Link } from '@tanstack/react-router'
import type { FormEvent } from 'react'
import { type EmailApp, type GetEmailResponse, type MailServer } from '../gen/nodekeep/v1/email_pb'
import { Actions, Button, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { NumberInText, Toggle } from '../ui/form'
import { Item, Rows, Load, LongName, Note, Page, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { usePropose } from '../ui/propose'
import { EmailOutcome } from './email-outcome'
import { useEmail } from './use-email'

export function EmailPage() {
  return (
    <Page title="Email" text="One mail server for Nodekeep and for every app that may use it." path={[{ title: 'Settings', link: { to: '/settings' } }]}>
      <Load from={useEmail()}>
        {(email) =>
          email.server ? (
            <>
              <Server server={email.server} />
              <Apps email={email} />
              {/* After a change, the form begins with what is saved. */}
              <Limit key={email.limit?.emails} limit={email.limit?.emails ?? 0} />
            </>
          ) : (
            <Section title="Mail server">
              <Item title="None" action={<ButtonLink word="Add mail server" to="/settings/mail-server" />}>
                With an account at a mail server, Nodekeep sends its messages by email, and apps can send invitations or reset a password.
              </Item>
            </Section>
          )
        }
      </Load>
    </Page>
  )
}

function Server({ server: { host, port, user } }: { server: MailServer }) {
  const password = (
    <Link to="/secrets" search={{ open: 'platform/messages/EMAIL_PASSWORD' }} className="link target">
      EMAIL_PASSWORD
    </Link>
  )
  return (
    <Section
      title="Mail server"
      actions={
        <>
          <ChangeButton word="Test" subject="the mail server" change={{ case: 'testAppEmail', value: {} }} />
          <ButtonLink word="Change" label="Change the mail server" to="/settings/mail-server" />
        </>
      }
    >
      <div className="flex flex-col gap-3">
        <dl className="flex flex-wrap gap-x-14 gap-y-3">
          {[['Server', host] as const, ['Port', `${port}, encrypted`] as const, ...(user ? [['User', user] as const, ['Password', password] as const] : [])].map(([name, value]) => (
            <div key={name}>
              <dt className="text-bone-3 type-small">{name}</dt>
              <dd className="break-all">{value}</dd>
            </div>
          ))}
        </dl>
        <p className="type-sentence text-bone-2">{user && 'No app sees the password: '}{user ? 'apps' : 'Apps'} hand their emails to Nodekeep, which sends them.</p>
      </div>
    </Section>
  )
}

function Apps({ email: { apps, problem } }: { email: GetEmailResponse }) {
  return (
    <Section title="Apps" note="each app gets its settings by itself">
      {problem && (
        <Note mark="look" title="Apps cannot send emails now">
          {problem} Nodekeep tries it again every minute.
        </Note>
      )}
      <Table
        label="Apps that send email"
        rows={apps}
        rowKey={({ app }) => app}
        empty="No app can send emails."
        columns={[
          {
            title: 'App',
            cell: ({ app, title, about }) => (
              <>
                <Link to="/apps/$name/network" params={{ name: app }} hash="email" className="link target">
                  {title}
                </Link>
                {about && <span className="second-line">{about}</span>}
              </>
            ),
          },
          { title: 'Sends as', cell: ({ sender }) => <LongName>{sender}</LongName>, stack: 'line' },
          { title: 'State', stack: 'side', cell: ({ on }) => (on ? <Status mark="good">may send</Status> : <span className="text-bone-3 whitespace-nowrap">sends nothing</span>) },
          {
            title: 'Last email',
            stack: 'line',
            cell: ({ last }) => (
              <>
                <span className="text-bone-3 @min-[640px]:hidden">Last email </span>
                {last ? <EmailOutcome email={last} withTime /> : <span className="text-bone-3">never</span>}
              </>
            ),
          },
          {
            title: '',
            cell: (app) => (
              <Actions>
                <EmailActions app={app} />
              </Actions>
            ),
          },
        ]}
      />
    </Section>
  )
}

/** What the app needs is clear if Nodekeep knows it. Otherwise, somebody has to look at it first. */
function EmailActions({ app: { app, title, on, known, variables } }: { app: EmailApp }) {
  if (on) {
    return (
      <>
        <ChangeButton word="Test" subject={`the emails of ${title}`} change={{ case: 'testAppEmail', value: { app } }} />
        <ChangeButton word="Turn off" subject={`the emails of ${title}`} change={{ case: 'setAppEmail', value: { part: { case: 'app', value: { app } } } }} />
      </>
    )
  }
  if (known && variables.length > 0) {
    return <ChangeButton word="Turn on" subject={`the emails of ${title}`} change={{ case: 'setAppEmail', value: { part: { case: 'app', value: { app, on: true, variables } } } }} />
  }
  return <ButtonLink word="Turn on" label={`Turn on the emails of ${title}`} to="/apps/$name/network" params={{ name: app }} hash="email" />
}

function Limit({ limit }: { limit: number }) {
  const start = { on: limit > 0, emails: String(limit || 100) }
  const { draft, change, savedBy } = useDraft('limit', start)
  const propose = usePropose(undefined, savedBy)
  const wanted = draft.on ? Number(draft.emails) : 0
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'setAppEmail', value: { part: { case: 'limit', value: { emails: wanted } } } })
  }
  return (
    <Section title="Limit">
      <form onSubmit={save} className="flex flex-col gap-3">
        <Rows>
          <Toggle
            title={
              <>
                At most
                <NumberInText label="Emails a day" value={draft.emails} onChange={(emails) => change({ emails, on: true })} />
                emails a day for each app
              </>
            }
            text="If somebody takes over an app, it cannot send spam in your name. You get a message."
            checked={draft.on}
            onChange={(on) => change({ on })}
          />
        </Rows>
        {wanted !== limit && <Button word="Save" submit className="self-start" disabled={draft.on && wanted === 0} busy={propose.isPending} />}
      </form>
    </Section>
  )
}
