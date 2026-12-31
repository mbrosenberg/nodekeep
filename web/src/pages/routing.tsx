import { Link, useSearch } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import type { Address, GetNetworkResponse } from '../gen/nodekeep/v1/network_pb'
import type { Route } from '../gen/nodekeep/v1/route_pb'
import { Actions, ButtonLink, ChangeButton, Filters, ServerLink } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, SaveOrCancel, SelectField } from '../ui/form'
import { dayOf, when } from '../ui/format'
import { Load, LongName, Note, Page, Section, Status, Table, Tabs } from '../ui/parts'
import { sections } from '../ui/sections'
import { useForm } from '../ui/propose'
import { useShow } from '../ui/way-back'
import { RouteFields } from './route-fields'
import { accessOf, addressOf, draftOf, routeOf, withContainer } from './routes'
import { useApp } from './use-app'
import { useNetwork } from './use-network'
import { useGroups } from './use-people'
import { useWorkloads } from './use-workloads'

/** What all pages about addresses have in common. */
export function RoutingFrame({ actions, children }: { actions?: ReactNode; children: (network: GetNetworkResponse) => ReactNode }) {
  const network = useNetwork()
  return (
    <Page title="Routing" text="Which address leads to which app." actions={actions}>
      <Tabs label="Routing" tabs={sections.routing.tabs} />
      <Load from={network}>{children}</Load>
    </Page>
  )
}

const filters: { title: string; from?: 'internet' | 'home'; matches: (route?: Route) => boolean }[] = [
  { title: 'All', matches: () => true },
  { title: 'Internet', from: 'internet', matches: (route) => route?.internet === true },
  { title: 'Home only', from: 'home', matches: (route) => route?.internet === false },
]

export function AddressesPage() {
  const { from } = useSearch({ from: '/routing' })
  const show = useShow<{ from: (typeof filters)[number]['from'] }>()
  const filter = filters.findIndex((filter) => filter.from === from)
  const groups = useGroups()
  return (
    <RoutingFrame actions={<ButtonLink word="Add address" to="/routing/address" />}>
      {({ addresses }) => (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <Filters filters={filters.map(({ title, matches }) => `${title} ${addresses.filter(({ route }) => matches(route)).length}`)} chosen={filter} onChoose={(index) => show({ from: filters[index]?.from })} />
          </div>
          <Table<Address>
            label="Addresses"
            rows={addresses.filter(({ route }) => filters[filter]?.matches(route))}
            rowKey={({ route }) => route?.host ?? ''}
            empty="There is none."
            columns={[
              {
                title: 'Address',
                cell: ({ route, certificate }) => (
                  <span className="block md:min-w-48">
                    <LongName>{route?.host ?? ''}</LongName>
                    <span className={`block font-sans max-md:hidden ${certificate?.endTime ? 'text-muted' : 'text-high'}`}>
                      {certificate?.endTime ? `Certificate until ${dayOf(certificate.endTime)}` : 'No certificate yet'}
                    </span>
                  </span>
                ),
              },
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
                cell: ({ route, tunnelTime, containerTime }) =>
                  route && (
                    <>
                      {accessOf(route, groups.data?.groups)}
                      <span className="text-muted block">{route.internet ? 'Internet' : 'Home only'}</span>
                      {tunnelTime && <span className="text-high block font-sans">Refused a tunnel {when(tunnelTime)}</span>}
                      {containerTime && <span className="text-high block font-sans">Refused a container {when(containerTime)}</span>}
                    </>
                  ),
              },
              { title: 'State', cell: ({ running, problem }) => (!running ? <Status tone="critical">does not run</Status> : problem ? <Status tone="critical">does not answer</Status> : <Status tone="good">runs</Status>) },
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
      {route.app ? <ButtonLink word="Change" label={`Change ${host}`} to="/routing/address" search={{ host }} /> : <ButtonLink word="Change" label={`Change ${host}`} to="/routing/domain" />}
      {route.app && <ChangeButton compact word="Remove" subject={host} change={{ case: 'removeRoute', value: { host } }} />}
    </Actions>
  )
}

/** Adds an address, or changes one. */
export function AddressPage() {
  const { host, app } = useSearch({ from: '/routing/address' })
  const network = useNetwork()
  const address = network.data?.addresses.find(({ route }) => route?.host === host)
  const route = address?.route
  const title = host ? `Change ${host}` : 'Add address'
  return (
    <Page title={title} path={[{ title: 'Routing', link: { to: '/routing' } }]}>
      <Load from={network}>
        {({ settings }) => (host && !route?.app ? <Note title="There is no such address of an app" action={<ButtonLink word="Back" to="/routing" />} /> : (
          <>
            {address && <Refusals address={address} />}
            <AddressForm key={JSON.stringify([host, app, route])} host={host} route={route} suggested={app} domain={settings?.domain ?? ''} />
          </>
        ))}
      </Load>
    </Page>
  )
}

/** Who could not open an address because it is for home only, and what to do about it. */
export function Refusals({ address: { route, title, tunnelTime, containerTime } }: { address: Address }) {
  const isApp = !!route?.app
  const open = isApp ? 'turn on “Reachable from the internet”' : 'turn on “Open Nodekeep from the internet”'
  const name = isApp ? 'this address' : `the address of ${title}`
  return (
    <>
      {tunnelTime && (
        <Note tone="high" title={`Somebody came through a tunnel ${when(tunnelTime)}, and was refused`}>
          A tunnel leads from the internet to {name}, which is for home only. Remove the address from the tunnel. If everyone should reach it there, {open}. A VPN that runs in a container looks like a tunnel too: use the VPN of Nodekeep instead.
        </Note>
      )}
      {containerTime && (
        <Note tone="high" title={`A container of this node asked for ${name} ${when(containerTime)}, and was refused`}>
          Containers are not at home, because a tunnel can end in one. If an app needs this one, {isApp && 'let it use the name of the container instead, or '}{open}.
        </Note>
      )}
    </>
  )
}

function AddressForm({ host, route, suggested, domain }: { host?: string; route?: Route; suggested?: string; domain: string }) {
  const apps = useWorkloads({ enabled: !route }).data?.apps ?? []
  const { draft, change, savedBy } = useDraft('address', { chosen: route?.app ?? suggested, route: draftOf(route) })
  // The list can still change, and the form shows the first of it.
  const name = (apps.find(({ name }) => name === draft.chosen) ?? apps[0])?.name ?? draft.chosen ?? ''
  const app = useApp(name).data
  const services = app?.composition?.services ?? []
  const shown = withContainer(draft.route, services, app?.routes)
  const { propose, cancel } = useForm({ to: '/routing' }, savedBy)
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
          <SelectField title="App" value={name} onChange={(chosen) => change({ chosen })} options={apps.map((app) => [app.name, app.title])} />
        </Fields>
      )}
      <Section title="Address" note="Nodekeep creates its name at home and its certificate">
        <RouteFields route={shown} onChange={(route) => change({ route })} services={services} example={`${name}.${domain}`} signOn={app?.signOn !== undefined} />
      </Section>
      <SaveOrCancel cancel={cancel} disabled={services.length === 0} pending={propose.isPending} />
    </form>
  )
}
