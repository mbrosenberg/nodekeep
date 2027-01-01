import { Link, useParams } from '@tanstack/react-router'
import type { FormEvent, ReactNode } from 'react'
import type { EmailApp, GetEmailResponse } from '../gen/nodekeep/v1/email_pb'
import { Button, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, LinesField } from '../ui/form'
import { count, when } from '../ui/format'
import { Facts, Load, LongName, Note, Page, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { usePropose } from '../ui/propose'
import { EmailOutcome } from './email-outcome'
import { linesOfService, variablesOfService } from './email-variables'
import { useEmail, useEmails } from './use-email'

/** How an app sends emails, and what it has sent. */
export function AppEmailPage() {
  const { app: name } = useParams({ from: '/settings/email/$app' })
  return (
    <Load from={useEmail()}>
      {(email) => {
        const app = email.apps.find(({ app }) => app === name)
        const title = app?.title ?? name
        const path = [
          { title: 'Settings', link: { to: '/settings' as const } },
          { title: 'Email', link: { to: '/settings/email' as const } },
        ]
        if (!app) {
          return (
            <Page title={`Emails of ${title}`} name={title} path={path}>
              <Note mark="none" title="This app cannot send emails" />
            </Page>
          )
        }
        return (
          <Page
            title={`Emails of ${title}`}
            name={title}
            text={app.about}
            path={path}
            status={app.on ? <Status mark="good">may send</Status> : <Status mark="off">sends nothing</Status>}
            actions={
              app.on && (
                <>
                  <ChangeButton word="Test" subject={`the emails of ${title}`} change={{ case: 'testAppEmail', value: { app: name } }} />
                  <ChangeButton word="Turn off" subject={`the emails of ${title}`} change={{ case: 'setAppEmail', value: { part: { case: 'app', value: { app: name } } } }} />
                </>
              )
            }
          >
            {email.server ? (
              <>
                {/* After a change, the form begins with what is saved. */}
                <Variables key={JSON.stringify([app.on, app.variables])} app={app} />
                <Values email={email} app={app} />
              </>
            ) : (
              <Note mark="look" title="There is no mail server" action={<ButtonLink word="Add mail server" to="/settings/mail-server" />}>
                Without one, no app can send emails.
              </Note>
            )}
            <Emails app={app} />
          </Page>
        )
      }}
    </Load>
  )
}

/** Says what somebody has to do so that the app sends emails. */
function adviceFor({ title, on, known, where, variables }: EmailApp) {
  if (where) return where
  if (known) return 'Nodekeep knows this app, and has filled them in.'
  if (variables.length > 0) return `Look whether they fit ${title}. Its documentation says what they mean.`
  if (on) return `There are none. Enter the values below in ${title}, or the variables that its documentation names.`
  return `Nodekeep has found none in the Compose file. Look into the documentation of ${title}. If it has no variables for email, turn it on without any, and enter the values below in the app.`
}

function Variables({ app }: { app: EmailApp }) {
  const { app: name, title, on, where, services, variables } = app
  const start = Object.fromEntries(services.map((service) => [service, linesOfService(variables, service)]))
  const { draft, change, savedBy } = useDraft(`variables of ${name}`, start)
  const propose = usePropose(undefined, savedBy)
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'setAppEmail', value: { part: { case: 'app', value: { app: name, on: true, variables: services.flatMap((service) => variablesOfService(draft[service] ?? '', service)) } } } })
  }
  const gone = [...new Set(variables.map(({ service }) => service))].filter((service) => !services.includes(service))
  const changed = gone.length > 0 || services.some((service) => draft[service] !== start[service])
  return (
    <Section title={where ? 'In the app' : 'Variables'} note={!where && 'the app gets them when it starts'}>
      <form onSubmit={save} className="flex flex-col gap-3">
        {gone.length > 0 && (
          <Note mark="look" title={`${title} has no service ${gone.join(', ')} any more`}>
            Nobody gets the variables that it had. Enter them for another service.
          </Note>
        )}
        <p className="type-sentence text-bone-2 max-w-3xl">{adviceFor(app)}</p>
        {!where && (
          <Fields>
            {services.map((service) => (
              <LinesField key={service} title={service} value={draft[service] ?? ''} onChange={(text) => change({ [service]: text })} placeholder="SMTP_HOST=${EMAIL_HOST}" />
            ))}
          </Fields>
        )}
        {on ? changed && <Button word="Save" submit className="self-start" disabled={propose.isPending} /> : <Button word="Turn on" submit label={`Turn on the emails of ${title}`} className="self-start" disabled={propose.isPending} />}
      </form>
    </Section>
  )
}

/** What stands for a value in a variable, and what somebody enters in an app without variables. */
function Values({ email: { relayHost, relayPort }, app: { app, on, sender, where } }: { email: GetEmailResponse; app: EmailApp }) {
  const password = on ? (
    <Link to="/secrets/edit" search={{ path: `apps/${app}`, name: 'NODEKEEP_EMAIL_PASSWORD' }} className="link">
      NODEKEEP_EMAIL_
      <wbr />
      PASSWORD
    </Link>
  ) : (
    'A random one, as soon as the app may send'
  )
  const values: [string, string, ReactNode][] = [
    ['Server', '${EMAIL_HOST}', relayHost],
    ['Port', '${EMAIL_PORT}', relayPort],
    ['Encryption', '', 'None. The emails go to Nodekeep inside of this node, and leave it encrypted.'],
    ['User', '${EMAIL_USER}', app],
    ['Password', '${EMAIL_PASSWORD}', password],
    ['Sender', '${EMAIL_FROM}', <LongName key="sender">{sender}</LongName>],
  ]
  return (
    <Section title="Values" note={!where && 'in a variable, the name stands for the value'}>
      <Facts
        facts={values.map(([title, name, value]) => [
          title,
          <span key={title} className="flex flex-wrap items-center justify-between gap-x-4">
            <span className="min-w-0">{value}</span>
            {!where && <code className="text-bone-3">{name}</code>}
          </span>,
        ])}
      />
    </Section>
  )
}

function Emails({ app: { app, title } }: { app: EmailApp }) {
  return (
    <Section title="Emails" note="within the last 30 days">
      <Load from={useEmails(app)}>
        {({ emails }) => (
          <Table
            label="Emails"
            rows={emails}
            rowKey={(email) => `${email.time?.seconds} ${email.time?.nanos}`}
            empty={`${title} has sent nothing.`}
            columns={[
              { title: 'Time', cell: ({ time }) => time && when(time) },
              { title: 'To', cell: ({ recipients }) => count(recipients, 'recipient') },
              { title: 'Result', cell: (email) => <EmailOutcome email={email} /> },
            ]}
          />
        )}
      </Load>
    </Section>
  )
}
