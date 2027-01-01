import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { Link, useSearch } from '@tanstack/react-router'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Address } from '../gen/nodekeep/v1/network_pb'
import type { Group } from '../gen/nodekeep/v1/people_pb'
import type { Route } from '../gen/nodekeep/v1/route_pb'
import type { Workload } from '../gen/nodekeep/v1/workload_pb'
import { Actions, ButtonLink, ChangeButton, Filters, ServerLink } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, Fields, type Option, SaveOrCancel, SelectField } from '../ui/form'
import { dayInText, milliseconds, when } from '../ui/format'
import { Line, Load, LongName, Note, Page, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { FilterRow } from '../ui/table-parts'
import { useForm } from '../ui/propose'
import { useShow } from '../ui/way-back'
import { AccessFields } from './access-fields'
import { DeviceFields } from './device-fields'
import { HowItWorks } from './how-it-works'
import { NetworkFrame } from './network'
import { changeOf, stateOfAddress } from './network-states'
import { OtherCertificate } from './other-certificate'
import { RouteFields } from './route-fields'
import { addressOf, draftOf, isAdded, openTo, type RouteDraft, routeOf, type Target, withContainer } from './routes'
import { StateButton } from './state-button'
import { useApp } from './use-app'
import { useNetwork } from './use-network'
import { useGroups } from './use-people'
import { useWorkloads } from './use-workloads'

const filters: { title: string; from?: 'internet' | 'home'; matches: (route?: Route) => boolean }[] = [
  { title: 'All', matches: () => true },
  { title: 'Internet', from: 'internet', matches: (route) => route?.internet === true },
  { title: 'Home only', from: 'home', matches: (route) => route?.internet === false },
]

export function AddressesPage() {
  const { from } = useSearch({ from: '/network/addresses' })
  const show = useShow<{ from: (typeof filters)[number]['from'] }>()
  const filter = filters.findIndex((filter) => filter.from === from)
  const groups = useGroups()
  const network = useNetwork()
  const workloads = useWorkloads()
  return (
    <NetworkFrame tab="Addresses" text="Which address leads to which app or device." actions={<ButtonLink word="Add address" to="/network/address" />}>
      <Load from={network}>
        {({ addresses }) => (
          <Load from={workloads}>
            {({ apps, platform }) => (
              <>
                <FilterRow>
                  <Filters label="Reachable from" filters={filters.map(({ title, matches }) => ({ title, count: addresses.filter(({ route }) => matches(route)).length }))} chosen={filter} onChoose={(index) => show({ from: filters[index]?.from })} />
                </FilterRow>
                <AddressTable addresses={addresses.filter(({ route }) => filters[filter]?.matches(route))} workloads={[...apps, ...platform]} groups={groups.data?.groups} empty="There is none." />
              </>
            )}
          </Load>
        )}
      </Load>
    </NetworkFrame>
  )
}

interface AddressTableProps {
  addresses: Address[]
  workloads: Workload[]
  groups?: Group[]
  empty: string
  /** Whether all of them lead to the app whose page it is. */
  ofApp?: boolean
}

/** Addresses with who can open them, and how they are. */
export function AddressTable({ addresses, workloads, groups, empty, ofApp }: AddressTableProps) {
  const place = ({ route }: Address) => (
    <span className="type-mono-small text-bone-3 mt-0.5 block leading-4! break-words">
      {route?.device?.address ?? route?.container}:{route?.port}
    </span>
  )
  return (
    <Table<Address>
      label="Addresses"
      rows={addresses}
      rowKey={({ route }) => route?.host ?? ''}
      empty={empty}
      columns={[
        {
          title: 'Address',
          width: 320,
          cell: ({ route, certificate }) => (
            <>
              <LongName>{route?.host ?? ''}</LongName>
              <span className="second-line">{certificate?.endTime ? `Certificate until ${dayInText(certificate.endTime)}` : 'No certificate yet'}</span>
            </>
          ),
        },
        {
          title: 'Leads to',
          width: 210,
          cell: (address) => {
            const { title, route } = address
            if (ofApp) return place(address)
            return (
              <>
                {route?.app ? (
                  <Link to="/apps/$name/network" params={{ name: route.app }} className="link target">
                    {title}
                  </Link>
                ) : (
                  title
                )}
                {place(address)}
              </>
            )
          },
        },
        { title: 'Open to', width: 210, stack: 'line', cell: (address) => <OpenTo address={address} groups={groups} ofApp={ofApp} /> },
        { title: 'State', width: 160, stack: 'side', cell: (address) => <State address={address} workloads={workloads} /> },
        { title: '', width: 150, cell: (address) => <AddressActions address={address} workloads={workloads} /> },
      ]}
    />
  )
}

function OpenTo({ address: { route, tunnelTime, containerTime }, groups, ofApp }: Pick<AddressTableProps, 'groups' | 'ofApp'> & { address: Address }) {
  if (!route) return null
  return (
    <>
      <span className="text-bone-2">{openTo([route], groups)}</span>
      <span className="second-line">
        {route.internet ? 'Internet' : 'Home only'}
        {route.appSignsIn && ', the app asks for the sign-in'}
      </span>
      {/* The page of an app explains it below. */}
      {!ofApp && tunnelTime && <Refused what="a tunnel" at={tunnelTime} />}
      {!ofApp && containerTime && <Refused what="a container" at={containerTime} />}
    </>
  )
}

const Refused = ({ what, at }: { what: string; at: Timestamp }) => (
  <Line mark="look" className="mt-1">
    Refused {what}
    <span className="second-line">{when(at)}</span>
  </Line>
)

interface StateProps {
  address: Address
  workloads: Workload[]
}

function State({ address, workloads }: StateProps) {
  const { mark, text } = stateOfAddress(address, workloads)
  return (
    <>
      <Status mark={mark}>{text}</Status>
      {mark === 'good' && address.answerTime && <span className="second-line pl-4">in {milliseconds(address.answerTime)}</span>}
    </>
  )
}

function AddressActions({ address, workloads }: StateProps) {
  const { route, tunnelTime, containerTime } = address
  if (!route) return null
  const { host } = route
  const change = changeOf(route)
  // The form says what to do for somebody who was refused.
  const repair = stateOfAddress(address, workloads).action ?? (tunnelTime || containerTime ? change : undefined)
  const open = host !== window.location.hostname && <ServerLink word="Open" href={addressOf(host)} label={`Open ${host}`} away />
  return (
    <Actions
      about={{ kind: SubjectKind.ROUTE, name: host }}
      of={host}
      more={
        <>
          {repair && open}
          {repair?.word !== 'Change' && <StateButton {...change} />}
          {isAdded(route) && <ChangeButton word="Remove" subject={host} change={{ case: 'removeRoute', value: { host } }} />}
        </>
      }
    >
      {repair ? <StateButton {...repair} /> : open}
    </Actions>
  )
}

/** Adds an address, or changes one. */
export function AddressPage() {
  const { host, app } = useSearch({ from: '/network/address' })
  const network = useNetwork()
  const address = network.data?.addresses.find(({ route }) => route?.host === host)
  const route = address?.route
  const title = host ? `Change ${host}` : 'Add address'
  return (
    <Page title={title} path={[{ title: 'Network', link: { to: '/network' } }, { title: 'Addresses', link: { to: '/network/addresses' } }]}>
      <Load from={network}>
        {({ settings }) => (host && !isAdded(route) ? <Note title="There is no such address of an app or a device" action={<ButtonLink word="Back" to="/network/addresses" />} /> : (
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
        <Note mark="look" title={`Somebody came through a tunnel ${when(tunnelTime)}, and was refused`}>
          A tunnel leads from the internet to {name}, which is for home only. Remove the address from the tunnel. If everyone should reach it there, {open}. A VPN that runs in a container looks like a tunnel too: use the VPN of Nodekeep instead.
        </Note>
      )}
      {containerTime && (
        <Note mark="look" title={`A container of this node asked for ${name} ${when(containerTime)}, and was refused`}>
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
  const { propose, cancel } = useForm({ to: '/network/addresses' }, { savedBy })
  return (
    <form
      className="flex flex-col gap-10"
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
