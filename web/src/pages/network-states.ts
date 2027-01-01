import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { LinkProps } from '@tanstack/react-router'
import type { Change } from '../api'
import type { GetFirewallResponse } from '../gen/nodekeep/v1/firewall_pb'
import type { Address, GetNetworkResponse } from '../gen/nodekeep/v1/network_pb'
import { type GetVpnResponse, VpnState } from '../gen/nodekeep/v1/vpn_pb'
import type { Workload } from '../gen/nodekeep/v1/workload_pb'
import { count, listOf, number, onDay, when } from '../ui/format'
import type { MarkKind } from '../ui/mark'
import type { Word } from '../ui/words'
import { acceptOf, isAdded } from './routes'

/** What to do about a state: a change, or a page that says more. */
export type StateAction = { word: Word; subject: string } & ({ change: Change; link?: never } | { link: LinkProps; change?: never })

/** How a part of the network is. */
export interface State {
  mark: MarkKind
  /** What a machine wrote is between backticks. */
  text: string
  action?: StateAction
}

/** Whether the container of an address is off because somebody wants that. */
export const isStopped = ({ route, running }: Address, apps: readonly Workload[]) =>
  !running && route?.app !== '' && !apps.find(({ name }) => name === route?.app)?.containers.find(({ name }) => name === route?.container)?.failed

export const isAnswering = ({ running, problem, otherCertificate }: Address) => running && problem === '' && !otherCertificate

/** What to do about an address that leads nowhere. */
export function repairOf({ route, otherCertificate }: Address): StateAction | undefined {
  if (!route) return undefined
  const { host, container } = route
  if (otherCertificate) return { word: 'Accept', subject: `the certificate of ${host}`, change: acceptOf(route, otherCertificate) }
  if (container) return { word: 'Open logs', subject: `of ${container}`, link: { to: '/containers/$name/logs', params: { name: container } } }
  return { word: 'Change', subject: host, link: { to: '/network/address', search: { host } } }
}

export function stateOfAddresses(addresses: readonly Address[], apps: readonly Workload[]): State {
  const good = addresses.filter(isAnswering)
  const stopped = addresses.filter((address) => isStopped(address, apps))
  const broken = addresses.filter((address) => !good.includes(address) && !stopped.includes(address))
  const answer = broken.length + stopped.length === 0 ? `All ${number(good.length)} answer.` : `${good.length === 0 ? 'None answers' : good.length === 1 ? '1 answers' : `${number(good.length)} answer`}.`
  const titles = (some: Address[]) => listOf([...new Set(some.map(({ title }) => title))])
  const [first] = broken
  if (first) {
    const one = broken.length === 1
    return {
      mark: 'wrong',
      text: `${answer} ${titles(broken)} ${one ? (first.otherCertificate ? 'shows another certificate' : first.running ? 'does not answer' : 'does not run') : 'do not work'}.`,
      action: one ? repairOf(first) : undefined,
    }
  }
  const off = stopped.length === 1 ? ` ${titles(stopped)} is stopped by you, so \`${stopped[0]?.route?.host}\` is off.` : stopped.length > 1 ? ` ${titles(stopped)} are stopped by you.` : ''
  const refused = addresses.find(({ tunnelTime }) => tunnelTime)
  if (refused?.tunnelTime && refused.route) {
    const { host } = refused.route
    return {
      mark: 'look',
      text: `${answer}${off} \`${host}\` has refused a tunnel ${when(refused.tunnelTime)}.`,
      action: { word: 'Change', subject: host, link: isAdded(refused.route) ? { to: '/network/address', search: { host } } : { to: '/network/domain' } },
    }
  }
  return { mark: 'good', text: answer + off }
}

export function stateOfNames({ names, resolvers, settings }: GetNetworkResponse): State {
  const resolver = resolvers.find(({ id }) => id === settings?.resolver)
  return { mark: 'good', text: `${count(names.length, 'name')} at home. Other names go to ${resolver ? `${resolver.title}, encrypted` : `\`${settings?.resolver ?? ''}\`, without encryption`}.` }
}

export function stateOfFirewall({ on, rules, blockedToday, attackers }: GetFirewallResponse): State {
  if (!on) return { mark: 'look', text: 'Off. Everyone in your network reaches every port of this node.', action: { word: 'Turn on', subject: 'the firewall', change: { case: 'setFirewall', value: { on: true } } } }
  const out = attackers.length > 0 ? `, and ${count(attackers.length, 'address', 'addresses')} for a day` : ''
  return { mark: 'good', text: `On, with ${count(rules.length, 'rule')}. Blocked ${count(Number(blockedToday), 'connection')} today${out}.` }
}

const turnOn: StateAction = { word: 'Turn on', subject: 'the VPN', change: { case: 'setVpn', value: { on: true } } }
const renew: StateAction = { word: 'Renew', subject: 'the sign-in', change: { case: 'renewVpn', value: {} } }
const show: StateAction = { word: 'Show', subject: 'what to do for the VPN', link: { to: '/network/vpn' } }

export function stateOfVpn(vpn: GetVpnResponse): State {
  const { state, managed, runId, devices, signInEndTime: end, signInEndsSoon, routeAllowed, namesMissing } = vpn
  if (runId) return { mark: 'running', text: 'It is changing.', action: show }
  switch (state) {
    case VpnState.ON: {
      const reach = `On. ${number(devices.length)} of your devices`
      if (!managed) return { mark: 'look', text: 'Tailscale is on, but Nodekeep has not set it up.', action: show }
      if (!routeAllowed || namesMissing) return { mark: 'look', text: `${reach}, but they do not reach your apps yet.`, action: show }
      const ends = end ? `, and the sign-in ${timestampMs(end) < Date.now() ? 'has ended' : `ends ${onDay(end)}`}` : ''
      return signInEndsSoon ? { mark: 'look', text: `${reach}${ends}.`, action: renew } : { mark: 'good', text: `${reach}${ends}.` }
    }
    case VpnState.CONNECTING:
      return { mark: 'running', text: 'It is connecting.' }
    case VpnState.BROKEN:
      return { mark: 'wrong', text: 'Tailscale does not run, so your devices reach the node only at home.', action: turnOn }
    case VpnState.SIGNED_OUT:
      return { mark: 'look', text: 'Somebody has to sign the node in again.', action: renew }
    case VpnState.UNAPPROVED:
      return { mark: 'look', text: 'An administrator of the network has to let the node in.', action: show }
    default:
      return { mark: 'off', text: 'Off. Your devices reach the node only at home.', action: managed || state === VpnState.MISSING ? turnOn : show }
  }
}
