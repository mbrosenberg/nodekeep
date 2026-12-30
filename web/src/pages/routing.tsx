import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import { api, Topic, useCall } from '../api'
import type { Address, GetNetworkResponse } from '../gen/nodekeep/v1/network_pb'
import type { Route } from '../gen/nodekeep/v1/route_pb'
import { Actions, Button, ButtonLink, ChangeButton, Filters, ServerLink } from '../ui/action'
import { Fields, SelectField } from '../ui/form'
import { dayOf } from '../ui/format'
import { Load, Note, Page, Section, Status, Table, Tabs } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { RouteFields } from './route-fields'
import { accessOf, addressOf, draftOf, routeOf } from './routes'
import { useNetwork } from './use-network'
import { useGroups } from './use-people'
import { useWorkloads } from './use-workloads'

/** What all pages about addresses have in common. */
export function RoutingFrame({ actions, children }: { actions?: ReactNode; children: (network: GetNetworkResponse) => ReactNode }) {
  const network = useNetwork()
  return (
    <Page title="Routing" text="Which address leads to which app." actions={actions}>
      <Tabs
        label="Routing"
        tabs={[
          { title: 'Addresses', link: { to: '/routing' } },
          { title: 'Domain and certificate', link: { to: '/routing/domain' } },
        ]}
      />
      <Load from={network}>
        {(data) => (
          <>
            <MovedNote network={data} />
            {children(data)}
          </>
        )}
      </Load>
    </Page>
  )
}

/** Says that the router has given the node another address, which no name leads to. */
export function MovedNote({ network: { address, settings } }: { network: GetNetworkResponse }) {
  if (!settings || !address || address === settings.address) return null
  return (
    <Note
      title={`The node has the address ${address} now`}
      action={<ChangeButton word="Fix" subject="the address of the node" change={{ case: 'changeSettings', value: { settings: { ...settings, address } } }} />}
    >
      The names at home still lead to {settings.address}. Give the node a fixed address in your router, so that this does not happen again.
    </Note>
  )
}

const filters: { title: string; matches: (route?: Route) => boolean }[] = [
  { title: 'All', matches: () => true },
  { title: 'Internet', matches: (route) => route?.internet === true },
  { title: 'Home only', matches: (route) => route?.internet === false },
]

export function AddressesPage() {
  const [filter, setFilter] = useState(0)
  const groups = useGroups()
  return (
    <RoutingFrame actions={<ButtonLink word="Add address" to="/routing/address" />}>
      {({ addresses }) => (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <Filters filters={filters.map(({ title, matches }) => `${title} ${addresses.filter(({ route }) => matches(route)).length}`)} chosen={filter} onChoose={setFilter} />
          </div>
          <Table<Address>
            label="Addresses"
            rows={addresses.filter(({ route }) => filters[filter]?.matches(route))}
            rowKey={({ route }) => route?.host ?? ''}
            empty="There is none."
            columns={[
              { title: 'Address', cell: ({ route }) => <span className="break-all">{route?.host}</span> },
              {
                title: 'Leads to',
                cell: ({ title, route }) => (
                  <>
                    {route?.app ? (
                      <Link to="/apps/$name" params={{ name: route.app }} className="link">
                        {title}
                      </Link>
                    ) : (
                      title
                    )}
                    <span className="text-muted block">
                      {route?.container}:{route?.port}
                    </span>
                  </>
                ),
              },
              {
                title: 'Who can open it',
                cell: ({ route }) =>
                  route && (
                    <>
                      {accessOf(route, groups.data?.groups)}
                      <span className="text-muted block">{route.internet ? 'Internet' : 'Home only'}</span>
                    </>
                  ),
              },
              { title: 'Certificate', wide: true, cell: ({ certificate }) => (certificate?.endTime ? <Status tone="good">until {dayOf(certificate.endTime)}</Status> : <Status tone="high">none yet</Status>) },
              { title: 'State', cell: ({ running }) => (running ? <Status tone="good">runs</Status> : <Status tone="critical">does not run</Status>) },
              { title: '', cell: (address) => <AddressActions address={address} /> },
            ]}
          />
        </>
      )}
    </RoutingFrame>
  )
}

function AddressActions({ address: { route } }: { address: Address }) {
  if (!route) return null
  const { host } = route
  return (
    <Actions>
      {host !== window.location.hostname && <ServerLink word="Open" href={addressOf(host)} label={`Open ${host}`} away />}
      {route.app && <ButtonLink word="Change" aria-label={`Change ${host}`} to="/routing/address" search={{ host }} />}
      {route.app && <ChangeButton compact word="Remove" subject={host} change={{ case: 'removeRoute', value: { host } }} />}
    </Actions>
  )
}

/** Adds an address, or changes one. */
export function AddressPage() {
  const { host, app } = useSearch({ from: '/routing/address' })
  const network = useNetwork()
  const route = network.data?.addresses.find(({ route }) => route?.host === host)?.route
  const title = host ? `Change ${host}` : 'Add address'
  return (
    <Page title={title} path={[{ title: 'Routing', link: { to: '/routing' } }]}>
      <Load from={network}>
        {({ settings }) => (host && !route?.app ? <Note title="There is no such address of an app" action={<ButtonLink word="Back" to="/routing" />} /> : <AddressForm key={JSON.stringify([host, route])} host={host} route={route} suggested={app} domain={settings?.domain ?? ''} />)}
      </Load>
    </Page>
  )
}

function AddressForm({ host, route, suggested, domain }: { host?: string; route?: Route; suggested?: string; domain: string }) {
  const apps = useWorkloads({ enabled: !route }).data?.apps ?? []
  const [chosen, setChosen] = useState(route?.app ?? suggested)
  const name = chosen ?? apps[0]?.name ?? ''
  const app = useCall(['app', name], (signal) => api.getApp({ name }, { signal }), { topics: [Topic.WORKLOADS], enabled: name !== '' })
  const services = app.data?.app?.composition?.services ?? []
  const [draft, setDraft] = useState(() => draftOf(route))
  const first = services.find((service) => service.ports.length > 0) ?? services[0]
  // Until the user chooses, the first container that listens to something is the best guess.
  const port = first?.ports[0] ?? app.data?.app?.routes.find((other) => other.container === first?.container)?.port
  const known = services.some((service) => service.container === draft.container)
  const shown = known || !first ? draft : { ...draft, container: first.container, port: String(port ?? draft.port) }
  const propose = usePropose()
  const navigate = useNavigate()
  return (
    <form
      className="flex flex-col gap-6"
      onSubmit={(event) => {
        event.preventDefault()
        propose.mutate({ case: 'setRoute', value: { host, route: routeOf(shown, name) } })
      }}
    >
      {!route && (
        <Fields>
          <SelectField title="App" value={name} onChange={setChosen} options={apps.map((app) => [app.name, app.title])} />
        </Fields>
      )}
      <Section title="Address" note="Nodekeep creates its name at home and its certificate">
        <RouteFields route={shown} onChange={setDraft} services={services} example={`${name}.${domain}`} />
      </Section>
      <div className="flex gap-3">
        <Button word="Cancel" onClick={() => void navigate({ to: '/routing' })} />
        <Button word="Save" submit disabled={services.length === 0 || propose.isPending} />
      </div>
    </form>
  )
}
