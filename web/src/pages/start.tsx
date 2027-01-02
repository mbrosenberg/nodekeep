import { Link } from '@tanstack/react-router'
import { api, Topic, useCall } from '../api'
import type { MyApp } from '../gen/nodekeep/v1/people_pb'
import type { GetSessionResponse } from '../gen/nodekeep/v1/session_pb'
import { Account } from '../ui/account'
import { dayInText } from '../ui/format'
import { Icon } from '../ui/icons'
import { Name } from '../ui/logo'
import { Empty, Load, Page, Rows } from '../ui/parts'
import { TrialNote } from './trial-note'
import { addressOf } from './routes'

/** The apps that whoever is signed in can open. It is all that somebody sees who is no administrator. */
export function StartPage({ session: { user, waitingRun } }: { session: GetSessionResponse }) {
  // Only administrators hear of events.
  const apps = useCall(['my-apps'], (signal) => api.listMyApps({}, { signal }), { topics: [Topic.NETWORK, Topic.PEOPLE, Topic.WORKLOADS], every: 15 })
  return (
    <div className="mx-auto flex w-full max-w-[592px] flex-col px-4 pt-6 pb-16 md:pt-16">
      {user?.admin ? (
        <Link to="/" aria-label="Nodekeep" className="target self-start">
          <Name />
        </Link>
      ) : (
        <Name />
      )}
      <main id="content" className="flex flex-col gap-6 pt-12">
        {waitingRun && <TrialNote id={waitingRun.id} />}
        <Page title="Your apps" text={`Everything you can open at ${window.location.hostname}.`}>
          <Load from={apps}>{({ apps }) => (apps.length === 0 ? <Empty>There is none that you can open yet.</Empty> : <Rows label="Your apps">{sorted(apps).map((app) => <App key={app.host} app={app} />)}</Rows>)}</Load>
        </Page>
      </main>
      <Account name={user?.name ?? ''} className="border-rule-1 mt-10 border-t pt-3" />
    </div>
  )
}

/** Those that run come first. */
const sorted = (apps: MyApp[]) => apps.toSorted((a, b) => Number(a.stopped) - Number(b.stopped))

function App({ app: { title, host, stopped, stopTime } }: { app: MyApp }) {
  const face = (
    <>
      <span aria-hidden="true" className="bg-ground-2 flex size-10 flex-none items-center justify-center rounded-lg text-[20px] font-semibold uppercase">
        {[...title][0]}
      </span>
      <span className="min-w-0 flex-1">
        <span className="type-name block truncate">{title}</span>
        {stopped ? <span className="type-small block">{stopTime ? `Stopped ${dayInText(stopTime)}` : 'Stopped'}</span> : <span className="type-mono-small text-bone-3 block truncate">{host}</span>}
      </span>
    </>
  )
  return (
    <li>
      {stopped ? (
        <div className="text-bone-3 flex h-16 items-center gap-4">{face}</div>
      ) : (
        <a href={addressOf(host)} className="hover:bg-ground-2 flex h-16 items-center gap-4">
          {face}
          <Icon name="out" className="text-bone-3" />
        </a>
      )}
    </li>
  )
}
