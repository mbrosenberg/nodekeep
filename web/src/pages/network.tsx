import type { ReactNode } from 'react'
import type { GetFirewallResponse } from '../gen/nodekeep/v1/firewall_pb'
import type { GetNetworkResponse } from '../gen/nodekeep/v1/network_pb'
import type { GetVpnResponse } from '../gen/nodekeep/v1/vpn_pb'
import { ButtonLink } from '../ui/action'
import { count, dayInText } from '../ui/format'
import { EntryPage, Facts, Line, Load, Section } from '../ui/parts'
import { Exposure } from './exposure'
import { useFirewall } from './use-firewall'
import { useNetwork } from './use-network'
import { useVpn } from './use-vpn'
import { vpnStates } from './vpn-state'

interface NetworkFrameProps {
  tab: string
  text?: ReactNode
  actions?: ReactNode
  children: ReactNode
}

/** What all pages about the network have in common. */
export function NetworkFrame(page: NetworkFrameProps) {
  return <EntryPage entry="network" counts={{ Addresses: useNetwork().data?.addresses.length }} {...page} />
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
      <Exposure />
      <Section title="Domain and certificate" actions={<ButtonLink word="Change" label="Change the domain and the certificate" to="/network/domain" />}>
        <Load from={network}>{(network) => <Domain network={network} />}</Load>
      </Section>
    </NetworkFrame>
  )
}

function Domain({ network: { settings, addresses } }: { network: GetNetworkResponse }) {
  if (!settings) return null
  const served = addresses[0]?.certificate // The first address is that of Nodekeep itself.
  const end = served?.endTime && `${served.issuer}, until ${dayInText(served.endTime)}`
  return (
    <Facts
      facts={[
        ['Domain', <span className="type-mono break-all">{settings.domain}</span>],
        ['Nodekeep', settings.internet ? 'Opens from the internet too' : 'Opens from home and over the VPN only'],
        ['Certificate', served?.overdue ? <Line mark="wrong">{end}. It should have been renewed already.</Line> : end ? `${end}. Nodekeep renews it before.` : 'There is none yet'],
        ['Router', `Has to forward port 443 (TCP) to ${settings.address}, for what is open to the internet`],
      ]}
    />
  )
}
