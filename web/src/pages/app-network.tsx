import type { App } from '../gen/nodekeep/v1/app_pb'
import type { Workload } from '../gen/nodekeep/v1/workload_pb'
import { ButtonLink } from '../ui/action'
import { Load, Section } from '../ui/parts'
import { AppEmail } from './app-email'
import { AppPage } from './app-page'
import { OutgoingConnections } from './outgoing'
import { AddressTable, Refusals } from './routing'
import { SingleSignOn } from './sign-on'
import { useNetwork } from './use-network'
import { useGroups } from './use-people'

/** How people get to an app and sign in, and what the app itself connects to. */
export function AppNetworkPage() {
  return (
    <AppPage tab="Network">
      {({ app, workload }) => (
        <>
          <Addresses app={app} workload={workload} />
          <SingleSignOn key={`${app.name} ${app.signOn?.callbacks.join()}`} app={app} />
          <OutgoingConnections app={app} />
          <AppEmail name={app.name} />
        </>
      )}
    </AppPage>
  )
}

function Addresses({ app: { name, title }, workload }: { app: App; workload?: Workload }) {
  const network = useNetwork()
  const groups = useGroups().data?.groups
  return (
    <Section title="Addresses" note="Where people open it" actions={<ButtonLink word="Add address" to="/network/address" search={{ app: name }} />}>
      <Load from={network}>
        {({ addresses }) => {
          const own = addresses.filter(({ route }) => route?.app === name)
          return (
            <>
              <AddressTable ofApp addresses={own} workloads={workload ? [workload] : []} groups={groups} empty={`${title} has no address, so nobody can open it.`} />
              {own.map((address) => (
                <Refusals key={address.route?.host} address={address} />
              ))}
            </>
          )
        }}
      </Load>
    </Section>
  )
}
