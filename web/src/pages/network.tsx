import { type LinkProps, useLocation } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import type { GetFirewallResponse } from '../gen/nodekeep/v1/firewall_pb'
import type { GetNetworkResponse } from '../gen/nodekeep/v1/network_pb'
import type { GetVpnResponse } from '../gen/nodekeep/v1/vpn_pb'
import { ButtonLink } from '../ui/action'
import { count, onDay } from '../ui/format'
import { Ledger, LedgerLine } from '../ui/ledger'
import { Literals } from '../ui/literals'
import { EntryPage, Facts, Line, Load, Section } from '../ui/parts'
import type { Word } from '../ui/words'
import { type State, stateOfAddresses, stateOfFirewall, stateOfNames, stateOfVpn } from './network-states'
import { WhoReachesWhat } from './reach-picture'
import { StateButton } from './state-button'
import { useFirewall } from './use-firewall'
import { useNetwork } from './use-network'
import { useVpn } from './use-vpn'
import { useWorkloads } from './use-workloads'
import { vpnStates } from './vpn-state'

interface NetworkFrameProps {
  tab: string
  text?: ReactNode
  actions?: ReactNode
  more?: ReactNode
  children: ReactNode
}

/** What all pages about the network have in common. */
export function NetworkFrame(page: NetworkFrameProps) {
  return <EntryPage entry="network" counts={{ Addresses: useNetwork().data?.addresses.length }} {...page} />
}

/**
 * Opens a form in the panel. It is out of sight as long as the form is open. It stays in the page for
 * that time, so that it has the focus again afterwards.
 */
export function FormLink({ word, kind = 'filled', to }: { word: Word; kind?: 'filled' | 'outlined'; to: '/network/names/name' | '/network/firewall/rule' }) {
  const isOpen = useLocation({ select: ({ pathname }) => pathname === to })
  return (
    <span className={isOpen ? 'hidden' : 'contents'}>
      <ButtonLink word={word} kind={kind} to={to} resetScroll={false} />
    </span>
  )
}

/** Says in a few words who can reach what. */
function summaryOf(network?: GetNetworkResponse, firewall?: GetFirewallResponse, vpn?: GetVpnResponse) {
  if (!network || !firewall || !vpn) return undefined
  const open = network.addresses.filter(({ route }) => route?.internet).length
  return [
    `${count(network.addresses.length, 'address', 'addresses')}, ${open === 0 ? 'none' : open} of them open to the internet.`,
    `The firewall is ${firewall.on ? 'on' : 'off'}.`,
    vpnStates[vpn.state],
  ].join(' ')
}

export function NetworkPage() {
  const network = useNetwork()
  return (
    <NetworkFrame tab="Overview" text={summaryOf(network.data, useFirewall().data, useVpn(60).data)}>
      <WhoReachesWhat />
      <Section title="State of the network">
        <States />
      </Section>
      <Section title="Domain and certificate" actions={<ButtonLink word="Change" label="Change the domain and the certificate" to="/network/domain" />}>
        <Load from={network}>{(network) => <Domain network={network} />}</Load>
      </Section>
    </NetworkFrame>
  )
}

interface StateLineProps {
  title: string
  link: LinkProps
  from: { error: unknown }
  state?: State
}

const StateLine = ({ title, link, from, state }: StateLineProps) => (
  <LedgerLine title={title} link={link} mark={state?.mark ?? 'none'} action={state?.action && <StateButton {...state.action} />}>
    {state ? <Literals>{state.text}</Literals> : from.error ? 'Nobody knows, because the node does not answer.' : '…'}
  </LedgerLine>
)

/** How each part of the network is, and the one thing to do if it is not well. */
function States() {
  const network = useNetwork()
  const workloads = useWorkloads()
  const firewall = useFirewall()
  const vpn = useVpn(60)
  return (
    <Ledger label="State of the network">
      <StateLine title="Addresses" link={{ to: '/network/addresses' }} from={network.error ? network : workloads} state={network.data && workloads.data && stateOfAddresses(network.data.addresses, [...workloads.data.apps, ...workloads.data.platform])} />
      <StateLine title="Names" link={{ to: '/network/names' }} from={network} state={network.data && stateOfNames(network.data)} />
      <StateLine title="Firewall" link={{ to: '/network/firewall' }} from={firewall} state={firewall.data && stateOfFirewall(firewall.data)} />
      <StateLine title="VPN" link={{ to: '/network/vpn' }} from={vpn} state={vpn.data && stateOfVpn(vpn.data)} />
    </Ledger>
  )
}

/** For which names the certificate is, and who has made it. */
function certificateOf({ settings, addresses }: GetNetworkResponse) {
  const served = addresses[0]?.certificate // The first address is that of Nodekeep itself.
  if (!served?.endTime) return 'There is none yet'
  const from = settings?.certificate?.method === 'dns' ? `One for \`*.${settings.domain}\`, over your DNS provider` : `One for each address, ${settings?.certificate?.method === 'own' ? 'from this node' : 'over HTTPS'}`
  return served.overdue ? (
    <Line mark="wrong">
      <Literals>{`${from}. It ends ${onDay(served.endTime)}, and should have been renewed already`}</Literals>
    </Line>
  ) : (
    <Literals>{`${from}. Ends ${onDay(served.endTime)}, and Nodekeep renews it before`}</Literals>
  )
}

function Domain({ network }: { network: GetNetworkResponse }) {
  const { settings } = network
  if (!settings) return null
  return (
    <Facts
      facts={[
        ['Domain', <span className="type-mono break-all">{settings.domain}</span>],
        ['Nodekeep', settings.internet ? 'Opens from the internet too' : 'Opens from home and the VPN only'],
        ['Certificate', certificateOf(network)],
        ['Router', <Literals>{`Has to forward port \`443\` to \`${settings.address}\``}</Literals>],
      ]}
    />
  )
}
