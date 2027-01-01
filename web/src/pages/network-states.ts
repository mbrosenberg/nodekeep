import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { LinkProps } from '@tanstack/react-router'
import type { Change } from '../api'
import type { GetFirewallResponse } from '../gen/nodekeep/v1/firewall_pb'
import type { Address, GetNetworkResponse } from '../gen/nodekeep/v1/network_pb'
import type { Route } from '../gen/nodekeep/v1/route_pb'
import { type GetVpnResponse, VpnState } from '../gen/nodekeep/v1/vpn_pb'
import { ContainerState, type Workload } from '../gen/nodekeep/v1/workload_pb'
import { count, listOf, nameOf, number, onDay, when } from '../ui/format'
import type { MarkKind } from '../ui/mark'
import type { Word } from '../ui/words'
import { stateOf } from './container-state'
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

/** How an address is. */
interface AddressState {
  /** Only what has answered, or has just started, is good. */
  mark: MarkKind
  text: string
  /** The same after the name of the app, such as "does not run". */
  says: string
  action?: StateAction
}

/** The page on which somebody changes an address. Those of Nodekeep itself belong to the domain. */
export const changeOf = (route: Route): StateAction => ({
  word: 'Change',
  subject: route.host,
  link: isAdded(route) ? { to: '/network/address', search: { host: route.host } } : { to: '/network/domain' },
})

const logsOf = (container: string): StateAction => ({ word: 'Show log', subject: `of ${container}`, link: { to: '/containers/$name/logs', params: { name: container } } })

/** What people read about a container that does not do its work. */
const troubles: Record<string, string> = { restarting: 'keeps restarting', unhealthy: 'does not pass its health check' }

/** Says how an address is. workloads are all apps and services, one of which may be behind it. */
export function stateOfAddress({ route, title, running, problem, otherCertificate, answerTime }: Address, workloads: readonly Workload[]): AddressState {
  if (!route) return { mark: 'wrong', text: 'does not work', says: 'does not work' }
  if (otherCertificate) {
    return { mark: 'wrong', text: 'other certificate', says: 'shows another certificate', action: { word: 'Accept', subject: `the certificate of ${route.host}`, change: acceptOf(route, otherCertificate) } }
  }
  const same = (text: string, mark: MarkKind, action?: StateAction): AddressState => ({ mark, text, says: text, action })
  const workload = workloads.find(({ name, containers }) => name === route.app || containers.some(({ name }) => name === route.container))
  const container = workload?.containers.find(({ name }) => name === route.container)
  if (workload?.stopTime && !running && !workload.problem) {
    const who = workload.stoppedByUser ? 'you' : nameOf(workload.stoppedBy)
    return { mark: 'off', text: 'stopped', says: who ? `is stopped by ${who}` : 'is stopped', action: { word: 'Start', subject: title, change: { case: 'start', value: { workload: workload.name } } } }
  }
  // A backup pauses the containers of an app for a moment.
  if (container?.state === ContainerState.PAUSED) return { mark: 'waits', text: 'paused', says: 'is paused' }
  if (!running) {
    return same('does not run', 'wrong', container ? logsOf(container.name) : workload ? { word: 'Show', subject: title, link: { to: '/apps/$name', params: { name: workload.name } } } : changeOf(route))
  }
  const own = container && stateOf(container)
  if (own?.mark === 'wrong') return { mark: 'wrong', text: own.text, says: troubles[own.text] ?? 'does not run', action: logsOf(route.container) }
  if (own?.mark === 'running') return { mark: 'running', text: own.text, says: `is ${own.text}` }
  if (problem) return same('does not answer', 'wrong', route.container ? logsOf(route.container) : changeOf(route))
  // The page may come, but an app without its database does not work.
  const broken = workload?.containers.find((container) => stateOf(container).mark === 'wrong')
  if (broken) return same('does not work', 'wrong', logsOf(broken.name))
  return answerTime ? same('answers', 'good') : same('runs', 'good')
}

const titlesIn = (some: { address: Address }[]) => [...new Set(some.map(({ address }) => address.title))]

/** Joins what there is to say about some addresses. Two of the same app are one thing. */
function sentenceOf(some: { address: Address; state: AddressState }[], many: string) {
  const titles = titlesIn(some)
  return titles.length === 0 ? '' : ` ${listOf(titles)} ${titles.length === 1 ? some[0]?.state.says : many}`
}

export function stateOfAddresses(addresses: readonly Address[], workloads: readonly Workload[]): State {
  const all = addresses.map((address) => ({ address, state: stateOfAddress(address, workloads) }))
  const marked = (mark: MarkKind) => all.filter(({ state }) => state.mark === mark)
  // Nobody asks the addresses of Nodekeep itself, but this page came through them.
  const isSilent = ({ address }: (typeof all)[number]) => !address.answerTime && isAdded(address.route)
  const silent = marked('good').filter(isSilent)
  const good = marked('good').length - silent.length
  const [wrong, off, waits, begins] = [marked('wrong'), marked('off'), marked('waits'), marked('running')]
  const text = [
    all.length === 0 ? 'There is none yet.' : good === all.length ? `All ${number(good)} answer.` : `${good === 0 ? 'None answers' : good === 1 ? '1 answers' : `${number(good)} answer`}.`,
    wrong.length > 0 && `${sentenceOf(wrong, 'do not work')}.`,
    silent.length > 0 && ` ${titlesIn(silent).length === 1 ? `${titlesIn(silent)[0]} runs, but has` : `${number(silent.length)} run, but have`} not answered yet.`,
    waits.length > 0 && `${sentenceOf(waits, 'are paused')}.`,
    begins.length > 0 && `${sentenceOf(begins, 'are starting')}.`,
    off.length > 0 && `${sentenceOf(off, 'are stopped')}${off.length === 1 ? `, so \`${off[0]?.address.route?.host}\` is off` : ''}.`,
  ]
    .filter(Boolean)
    .join('')
  if (wrong.length > 0) {
    const [first, ...others] = wrong
    return { mark: 'wrong', text, action: others.length === 0 ? first?.state.action : { word: 'Show', subject: 'the addresses', link: { to: '/network/addresses' } } }
  }
  const refused = addresses.find(({ tunnelTime, containerTime }) => tunnelTime || containerTime)
  const at = refused?.tunnelTime ?? refused?.containerTime
  if (refused?.route && at) {
    return { mark: 'look', text: `${text} \`${refused.route.host}\` has refused a ${refused.tunnelTime ? 'tunnel' : 'container'} ${when(at)}.`, action: changeOf(refused.route) }
  }
  return { mark: 'good', text }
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
  // Taking over a Tailscale of somebody else changes more than its state, so the page about it says what.
  const orShow = (action: StateAction) => (managed || state === VpnState.MISSING ? action : show)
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
      return { mark: 'wrong', text: 'Tailscale does not run, so your devices reach the node only at home.', action: orShow(turnOn) }
    case VpnState.SIGNED_OUT:
      return { mark: 'look', text: 'Somebody has to sign the node in again.', action: orShow(renew) }
    case VpnState.UNAPPROVED:
      return { mark: 'look', text: 'An administrator of the network has to let the node in.', action: show }
    default:
      return { mark: 'off', text: 'Off. Your devices reach the node only at home.', action: orShow(turnOn) }
  }
}
