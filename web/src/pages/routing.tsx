import { Link, useSearch } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import type { Address, GetNetworkResponse } from '../gen/nodekeep/v1/network_pb'
import type { Route } from '../gen/nodekeep/v1/route_pb'
import { Actions, ButtonLink, ChangeButton, Filters, ServerLink } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, Fields, type Option, SaveOrCancel, SelectField } from '../ui/form'
import { dayOf, when } from '../ui/format'
import { Load, LongName, Note, Page, Section, Status, Table, Tabs } from '../ui/parts'
import { sections } from '../ui/sections'
import { useForm } from '../ui/propose'
import { useShow } from '../ui/way-back'
import { AccessFields } from './access-fields'
import { DeviceFields } from './device-fields'
import { HowItWorks } from './how-it-works'
import { OtherCertificate } from './other-certificate'
import { RouteFields } from './route-fields'
import { acceptOf, accessOf, addressOf, draftOf, isAdded, type RouteDraft, routeOf, type Target, withContainer } from './routes'
import { useApp } from './use-app'
import { useNetwork } from './use-network'
import { useGroups } from './use-people'
import { useWorkloads } from './use-workloads'

/** What all pages about addresses have in common. */
export function RoutingFrame({ actions, children }: { actions?: ReactNode; children: (network: GetNetworkResponse) => ReactNode }) {
  const network = useNetwork()
  return (
    <Page title="Routing" text="Which address leads to which app or device." actions={actions}>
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
                      {route?.device?.address ?? route?.container}:{route?.port}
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
              {
                title: 'State',
                cell: ({ route, running, problem, otherCertificate }) =>
                  !running ? (
                    <Status tone="critical">does not run</Status>
                  ) : otherCertificate ? (
                    <Status tone="critical">another certificate</Status>
                  ) : problem ? (
                    <Status tone="critical">does not answer</Status>
                  ) : (
                    <Status tone="good">{route?.device ? 'answers' : 'runs'}</Status>
                  ),
              },
              { title: '', cell: (address) => <AddressActions address={address} /> },
            ]}
          />
        </>
      )}
    </RoutingFrame>
  )
}

function AddressActions({ address: { route, otherCertificate } }: { address: Address }) {
  if (!route) return null
  const { host } = route
  return (
    <Actions>
      {otherCertificate && <ChangeButton word="Accept" subject={`the certificate of ${host}`} change={acceptOf(route, otherCertificate)} />}
      {host !== window.location.hostname && <ServerLink word="Open" href={addressOf(host)} label={`Open ${host}`} away />}
      {isAdded(route) ? <ButtonLink word="Change" label={`Change ${host}`} to="/routing/address" search={{ host }} /> : <ButtonLink word="Change" label={`Change ${host}`} to="/routing/domain" />}
      {isAdded(route) && <ChangeButton compact word="Remove" subject={host} change={{ case: 'removeRoute', value: { host } }} />}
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
        {({ settings }) => (host && !isAdded(route) ? <Note title="There is no such address of an app or a device" action={<ButtonLink word="Back" to="/routing" />} /> : (
          <>
            {address && <Refusals address={address} />}
            {route && address?.otherCertificate && <OtherCertificate route={route} known={address.deviceCertificate} other={address.otherCertificate} />}
            <AddressForm key={JSON.stringify([host, app, route])} host={host} address={address} suggested={app} domain={settings?.domain ?? ''} />
          </>
        ))}
      </Load>
    </Page>
  )
}

/** Who could not open an address because it is for home only, and what to do about it. */
export function Refusals({ address: { route, title, tunnelTime, containerTime } }: { address: Address }) {
  const isApp = !!route?.app
  const open = isAdded(route) ? 'turn on “Reachable from the internet”' : 'turn on “Open Nodekeep from the internet”'
  const name = isAdded(route) ? 'this address' : `the address of ${title}`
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

const targets: Option<Target>[] = [
  { value: 'app', title: 'An app', text: 'A container that Nodekeep manages. It can use the network of the node, as Home Assistant does.' },
  { value: 'device', title: 'A device at home', text: 'A NAS, a printer, a camera, or another server.' },
]

function AddressForm({ host, address, suggested, domain }: { host?: string; address?: Address; suggested?: string; domain: string }) {
  const route = address?.route
  const apps = useWorkloads({ enabled: !route }).data?.apps ?? []
  const { draft, change, savedBy } = useDraft('address', { chosen: route?.app ?? suggested, route: draftOf(route) })
  // The list can still change, and the form shows the first of it.
  const name = (apps.find(({ name }) => name === draft.chosen) ?? apps[0])?.name ?? draft.chosen ?? ''
  const isDevice = draft.route.target === 'device'
  const app = useApp(isDevice ? '' : name).data
  const services = app?.composition?.services ?? []
  const shown = isDevice ? draft.route : withContainer(draft.route, services, app?.routes)
  const onChange = (route: RouteDraft) => change({ route })
  const { propose, cancel } = useForm({ to: '/routing' }, savedBy)
  return (
    <form
      className="flex flex-col gap-6"
      onSubmit={(event) => {
        event.preventDefault()
        propose.mutate({ case: 'setRoute', value: { host, route: routeOf(shown, name, route) } })
      }}
    >
      {!route && (
        <Section title="Leads to">
          <Choice label="Leads to" options={targets} value={draft.route.target} onChange={(target) => onChange({ ...draft.route, target, port: '', https: false })} />
        </Section>
      )}
      {isDevice ? (
        <Section title="Device">
          <DeviceFields route={shown} onChange={onChange} domain={domain} />
        </Section>
      ) : (
        <Section title="Address" note="Nodekeep creates its name at home and its certificate">
          {!route && (
            <Fields>
              <SelectField title="App" value={name} onChange={(chosen) => change({ chosen })} options={apps.map((app) => [app.name, app.title])} />
            </Fields>
          )}
          <RouteFields route={shown} onChange={onChange} services={services} example={`${name}.${domain}`} />
        </Section>
      )}
      <Section title="Who can open it">
        <AccessFields route={shown} onChange={onChange} signOn={app?.signOn !== undefined} />
      </Section>
      <HowItWorks route={shown} app={name} address={address} />
      <SaveOrCancel cancel={cancel} disabled={!isDevice && services.length === 0} pending={propose.isPending} />
    </form>
  )
}
