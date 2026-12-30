import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { ReactNode } from 'react'
import { type GetVpnResponse, type VpnDevice, VpnState } from '../gen/nodekeep/v1/vpn_pb'
import { ButtonLink, ChangeButton, ServerLink } from '../ui/action'
import { CopyButton, CopyText } from '../ui/copy-text'
import { when } from '../ui/format'
import { Columns, Facts, Load, Note, Page, Section, Status, Table } from '../ui/parts'
import type { Tone } from '../ui/tone'
import { useNow } from '../ui/use-now'
import { useVpn } from './use-vpn'

const machines = 'https://login.tailscale.com/admin/machines'
const dns = 'https://login.tailscale.com/admin/dns'

const states: Record<VpnState, { tone: Tone; text: string }> = {
  [VpnState.UNSPECIFIED]: { tone: 'muted', text: 'unknown' },
  [VpnState.MISSING]: { tone: 'muted', text: 'off' },
  [VpnState.BROKEN]: { tone: 'critical', text: 'does not work' },
  [VpnState.SIGNED_OUT]: { tone: 'high', text: 'signed out' },
  [VpnState.UNAPPROVED]: { tone: 'high', text: 'not approved yet' },
  [VpnState.OFF]: { tone: 'muted', text: 'off' },
  [VpnState.CONNECTING]: { tone: 'running', text: 'connecting' },
  [VpnState.ON]: { tone: 'good', text: 'on' },
}

export function VpnPage() {
  const vpn = useVpn()
  const { data } = vpn
  const state = data && states[data.state]
  return (
    <Page
      title="VPN"
      text="How your own devices reach the node when they are not at home."
      status={state && <Status tone={state.tone}>{state.text}</Status>}
      actions={data?.managed && data.state !== VpnState.MISSING && !data.runId && <Changes state={data.state} />}
    >
      <Load from={vpn}>
        {(data) => (
          <>
            <Advice vpn={data} />
            {data.state === VpnState.ON ? (
              <Columns side={<ThisNode vpn={data} />}>
                <Devices devices={data.devices} account={data.account} />
              </Columns>
            ) : (
              data.name && <ThisNode vpn={data} />
            )}
          </>
        )}
      </Load>
    </Page>
  )
}

function Changes({ state }: { state: VpnState }) {
  return (
    <>
      {(state === VpnState.ON || state === VpnState.CONNECTING) && <ChangeButton word="Turn off" subject="the VPN" change={{ case: 'setVpn', value: { on: false } }} />}
      <ChangeButton word="Remove" subject="the VPN" change={{ case: 'removeVpn', value: {} }} />
    </>
  )
}

/** What the user has to do until everything works. */
function Advice({ vpn }: { vpn: GetVpnResponse }) {
  const now = useNow(true)
  const { state, managed, runId } = vpn
  const on = { case: 'setVpn', value: { on: true } } as const
  const turnOn = <ChangeButton word="Turn on" subject="the VPN" change={on} />
  if (runId) {
    return (
      <Note tone="calm" title="The VPN is changing" action={<ButtonLink word="Show" label="Show the run" to="/runs/$id" params={{ id: runId }} />}>
        The run may wait for you to sign the node in.
      </Note>
    )
  }
  if (state === VpnState.MISSING) {
    return (
      <Note tone="calm" title="Your devices can reach the apps from anywhere" action={turnOn}>
        Nodekeep installs Tailscale for that. Your router needs no open port. You need an account of Tailscale, and a free one is enough.
      </Note>
    )
  }
  if (!managed) {
    return (
      <Note tone="calm" title="Nodekeep has not set up this Tailscale" action={<ChangeButton word="Take over" subject="Tailscale" change={on} />}>
        Nodekeep can lead its devices to the apps. The other routes of the node stay. Nodekeep turns off the automatic updates of Tailscale, and its DNS on this node.
        {state !== VpnState.ON && ' It also turns Tailscale on.'}
      </Note>
    )
  }
  switch (state) {
    case VpnState.BROKEN:
      return (
        <Note title="Tailscale does not run" action={turnOn}>
          Your devices reach the node only at home.
        </Note>
      )
    case VpnState.SIGNED_OUT:
      return (
        <Note tone="high" title="Somebody has to sign the node in" action={<ChangeButton word="Renew" subject="the sign-in" change={{ case: 'renewVpn', value: {} }} />}>
          Until then, your devices do not reach it over the VPN.
        </Note>
      )
    case VpnState.UNAPPROVED:
      return (
        <Step title="Approve the node" href={machines}>
          An administrator of the network has to let it in. Choose “<NodeName name={vpn.name} />” under “Machines” at Tailscale, and then “Approve”.
        </Step>
      )
    case VpnState.OFF:
      return (
        <Note tone="calm" title="Your devices do not reach the node over the VPN" action={turnOn}>
          {vpn.signInEndTime && timestampMs(vpn.signInEndTime) < now ? 'Its sign-in has ended, so somebody has to sign it in again.' : 'The node stays signed in.'}
        </Note>
      )
    case VpnState.ON:
      return <Steps vpn={vpn} />
    default:
      return null
  }
}

/** What only the user can do, in the console of Tailscale. */
function Steps({ vpn: { name, homeAddress, domain, routeAllowed, namesKnown } }: { vpn: GetVpnResponse }) {
  return (
    <>
      {!routeAllowed && (
        <Step title="Allow the route to the apps" href={machines}>
          Choose “<NodeName name={name} />” under “Machines” at Tailscale, then “Edit route settings”, and turn on the route with {homeAddress}.
        </Step>
      )}
      {!namesKnown && (
        <Step title="Let your devices find the names of the apps" href={dns}>
          Under “DNS” at Tailscale, choose “Add nameserver” and “Custom”. Turn on “Restrict to domain”, and enter these values:
          <dl className="mt-2 grid grid-cols-[auto_1fr] items-center gap-x-4 gap-y-2">
            <Value name="Nameserver" value={homeAddress} />
            <Value name="Domain" value={domain} />
          </dl>
        </Step>
      )}
    </>
  )
}

function Step({ title, href, children }: { title: string; href: string; children: ReactNode }) {
  return (
    <Note tone="high" title={title} action={<ServerLink word="Open" href={href} label={`Open Tailscale: ${title}`} away />}>
      {children}
    </Note>
  )
}

/** It can be long, and then breaks anywhere. */
const NodeName = ({ name }: { name: string }) => <span className="break-all">{name}</span>

function Value({ name, value }: { name: string; value: string }) {
  return (
    <>
      <dt>{name}</dt>
      <dd className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <code className="text-ink break-all">{value}</code>
        <CopyButton text={value} label={name} />
      </dd>
    </>
  )
}

/** How long before its end a sign-in is a reason to do something. */
const soon = 14 * 86_400_000

function ThisNode({ vpn: { name, address, account, network, signInEndTime, managed, state, runId } }: { vpn: GetVpnResponse }) {
  const now = useNow(true)
  const ended = signInEndTime && timestampMs(signInEndTime) < now
  const facts: [string, ReactNode][] = [
    ['Name', name],
    ['Address', address],
    ['Account', account],
    ['Network', network],
    [ended ? 'Sign-in ended' : 'Sign-in ends', signInEndTime && (timestampMs(signInEndTime) - now < soon ? <Status tone="high">{when(signInEndTime)}</Status> : when(signInEndTime))],
  ]
  return (
    <Section title="This node" actions={managed && state === VpnState.ON && signInEndTime && !runId && <ChangeButton quiet word="Renew" subject="the sign-in" change={{ case: 'renewVpn', value: {} }} />}>
      <Facts facts={facts.filter(([, value]) => value)} />
    </Section>
  )
}

// Tailscale writes the others as their makers do.
const systems: Record<string, string> = { android: 'Android', linux: 'Linux', windows: 'Windows' }

function Devices({ devices, account: own }: { devices: VpnDevice[]; account: string }) {
  return (
    <Section
      title="Devices"
      note={
        <>
          <a href="https://tailscale.com/download" target="_blank" rel="noreferrer" className="link">
            Install Tailscale
          </a>{' '}
          on each one, and sign in there
        </>
      }
    >
      <Table
        label="Devices"
        rows={devices}
        rowKey={({ name, address }) => `${name} ${address}`}
        empty="There is none yet."
        columns={[
          {
            title: 'Device',
            cell: ({ name, account }) => (
              <span className="max-md:break-all">
                {name}
                {account && account !== own && <span className="text-muted block">{account}</span>}
              </span>
            ),
          },
          { title: 'Address', cell: ({ address }) => address },
          { title: 'System', wide: true, cell: ({ system }) => systems[system] ?? system },
          {
            title: 'State',
            cell: ({ online, lastTime }) => (online ? <Status tone="good">online</Status> : <Status tone="muted">{lastTime ? `last online ${when(lastTime)}` : 'offline'}</Status>),
          },
        ]}
      />
      {devices.some(({ system }) => system === 'linux') && (
        <CopyText title="Linux uses the route to the apps only after this command, once on each device." label="the command" text="sudo tailscale set --accept-routes" />
      )}
    </Section>
  )
}
