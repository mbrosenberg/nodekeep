import { VpnState } from '../gen/nodekeep/v1/vpn_pb'
import { count, when } from '../ui/format'
import { type Area, mono, namesOf, type State, strong } from './area'

const vpn = { word: 'Show', subject: 'the VPN', link: { to: '/network/vpn' } } as const
const renew = { word: 'Renew', subject: 'the sign-in of the VPN', change: { case: 'renewVpn', value: {} } } as const

export const network: Area = {
  title: 'Network',
  icon: 'globe',
  link: { to: '/network' },
  tabs: [
    { title: 'Overview', link: { to: '/network' } },
    { title: 'Addresses', link: { to: '/network/addresses' } },
    { title: 'Names', link: { to: '/network/names' } },
    { title: 'Firewall', link: { to: '/network/firewall' } },
    { title: 'VPN', link: { to: '/network/vpn' } },
  ],
  look: ({ network }) => {
    if (!network) return
    const { addresses, internetAddresses, firewall, openPorts, overdueCertificates, otherCertificates, silentDevices, vpn: state, vpnEndTime, vpnMisled, refusingAddresses } = network
    const states: State[] = []
    if (overdueCertificates[0]) {
      states.push({
        level: 'wrong',
        sentence: [`The certificate${overdueCertificates.length === 1 ? '' : 's'} of `, strong(namesOf(overdueCertificates, 'address', 'addresses')), overdueCertificates.length === 1 ? ' has not been renewed.' : ' have not been renewed.'],
        action: { word: 'Show', subject: 'the domain and the certificate', link: { to: '/network/domain' } },
      })
    }
    for (const [hosts, text] of [
      [otherCertificates, 'shows another certificate, so nobody gets there.'],
      [silentDevices, 'does not answer.'],
    ] as const) {
      const [host, ...others] = hosts
      if (!host) continue
      states.push({
        level: 'wrong',
        tab: 'Addresses',
        sentence: ['The device at ', mono(host), ` ${text}`],
        action: { word: 'Show', subject: host, link: others.length > 0 ? { to: '/network/addresses' } : { to: '/network/address', search: { host } } },
      })
    }
    if (state === VpnState.BROKEN) states.push({ level: 'wrong', tab: 'VPN', sentence: ['The VPN does not work.'], action: vpn })
    if (!firewall) {
      states.push({
        level: 'look',
        tab: 'Firewall',
        sentence: ['The firewall is ', strong('off'), ', so everyone at home reaches every port.'],
        action: { word: 'Turn on', subject: 'the firewall', change: { case: 'setFirewall', value: { on: true } } },
      })
    }
    if (state === VpnState.SIGNED_OUT) states.push({ level: 'look', tab: 'VPN', sentence: ['The sign-in of the VPN has ended, so your devices reach the node only at home.'], action: renew })
    if (vpnEndTime) states.push({ level: 'look', tab: 'VPN', sentence: ['The sign-in of the VPN ends ', strong(when(vpnEndTime)), '.'], action: renew })
    if (vpnMisled) states.push({ level: 'look', tab: 'VPN', sentence: ['The VPN leads to an address that the node does not have any more.'], action: vpn })
    if (state === VpnState.UNAPPROVED) states.push({ level: 'look', tab: 'VPN', sentence: ['An administrator of the VPN has to let the node in.'], action: vpn })
    const [refusing] = refusingAddresses
    if (refusing) {
      states.push({
        level: 'look',
        tab: 'Addresses',
        sentence: [mono(refusing), ' is for home only, and has refused somebody who came through a tunnel or from a container.'],
        action: { word: 'Show', subject: 'the addresses', link: { to: '/network/addresses' } },
      })
    }
    return {
      sentence: [`${count(addresses, 'address', 'addresses')}, ${internetAddresses === 0 ? 'none' : internetAddresses} of them open to the internet.`],
      more: [`The firewall is on, and ${openPorts === 1 ? '1 port is' : `${openPorts === 0 ? 'no' : openPorts} ports are`} open at home.`],
      states,
    }
  },
  owns: (change) => ['changeSettings', 'setVpn', 'renewVpn', 'removeVpn'].includes(change),
}
