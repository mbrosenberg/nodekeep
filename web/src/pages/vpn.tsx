import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { ReactNode } from 'react'
import { type GetVpnResponse, type VpnDevice, VpnState } from '../gen/nodekeep/v1/vpn_pb'
import { ButtonLink, ChangeButton, ServerLink } from '../ui/action'
import { CopyButton, CopyText } from '../ui/copy-text'
import { when } from '../ui/format'
import { Columns, Facts, Load, LongName, Note, Page, Section, Status, Table } from '../ui/parts'
import type { MarkKind } from '../ui/mark'
import { useNow } from '../ui/use-now'
import { useVpn } from './use-vpn'

const machines = 'https://login.tailscale.com/admin/machines'
const dns = 'https://login.tailscale.com/admin/dns'

const states: Record<VpnState, { mark: MarkKind; text: string }> = {
  [VpnState.UNSPECIFIED]: { mark: 'none', text: 'unknown' },
  [VpnState.MISSING]: { mark: 'off', text: 'off' },
  [VpnState.BROKEN]: { mark: 'wrong', text: 'does not work' },
  [VpnState.SIGNED_OUT]: { mark: 'look', text: 'signed out' },
  [VpnState.UNAPPROVED]: { mark: 'look', text: 'not approved yet' },
  [VpnState.OFF]: { mark: 'off', text: 'off' },
  [VpnState.CONNECTING]: { mark: 'running', text: 'connecting' },
  [VpnState.ON]: { mark: 'good', text: 'on' },
}

export function VpnPage() {
  const vpn = useVpn()
  const { data } = vpn
  const state = data && states[data.state]
  return (
    <Page
      title="VPN"
      text="How your own devices reach the node when they are not at home."
      status={state && <Status mark={state.mark}>{state.text}</Status>}
      actions={data?.managed && !data.runId && <Changes state={data.state} />}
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
      <Note mark="none" title="The VPN is changing" action={<ButtonLink word="Show" label="Show the run" to="/runs/$id" params={{ id: runId }} />}>
        The run may wait for you to sign the node in.
      </Note>
    )
  }
  if (state === VpnState.MISSING) {
    return (
      <Note mark="none" title="Your devices can reach the apps from anywhere" action={turnOn}>
        Nodekeep installs Tailscale for that. Your router needs no open port. You need an account of Tailscale, and a free one is enough.
      </Note>
    )
  }
  if (!managed) {
    return (
      <Note mark="none" title="Nodekeep has not set up this Tailscale" action={<ChangeButton word="Take over" subject="Tailscale" change={on} />}>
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
        <Note mark="look" title="Somebody has to sign the node in" action={<ChangeButton word="Renew" subject="the sign-in" change={{ case: 'renewVpn', value: {} }} />}>
          Until then, your devices do not reach it over the VPN.
        </Note>
      )
    case VpnState.UNAPPROVED:
      return (
        <Step title="Approve the node" href={machines}>
          An administrator of the network has to let it in. Choose “<LongName>{vpn.name}</LongName>” under “Machines” at Tailscale, and then “Approve”.
        </Step>
      )
    case VpnState.OFF:
      return (
        <Note mark="none" title="Your devices do not reach the node over the VPN" action={turnOn}>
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
function Steps({ vpn: { name, homeAddress, domain, routeAllowed, namesMissing } }: { vpn: GetVpnResponse }) {
  return (
    <>
      {!routeAllowed && (
        <Step title="Allow the route to the apps" href={machines}>
          Choose “<LongName>{name}</LongName>” under “Machines” at Tailscale, then “Edit route settings”, and turn on the route with {homeAddress}.
        </Step>
      )}
      {namesMissing && (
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
    <Note mark="look" title={title} action={<ServerLink word="Open" href={href} label={`Open Tailscale: ${title}`} away />}>
      {children}
    </Note>
  )
}

function Value({ name, value }: { name: string; value: string }) {
  return (
    <>
      <dt>{name}</dt>
      <dd className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <code className="text-bone-1 break-all">{value}</code>
        <CopyButton text={value} label={name} />
      </dd>
    </>
  )
}

function ThisNode({ vpn: { name, address, account, network, signInEndTime, signInEndsSoon, managed, state, runId } }: { vpn: GetVpnResponse }) {
  const now = useNow(true)
  const ended = signInEndTime && timestampMs(signInEndTime) < now
  const facts: [string, ReactNode][] = [
    ['Name', name],
    ['Address', address],
    ['Account', account],
    ['Network', network],
    [ended ? 'Sign-in ended' : 'Sign-in ends', signInEndTime && (signInEndsSoon ? <Status mark="look">{when(signInEndTime)}</Status> : when(signInEndTime))],
  ]
  return (
    <Section title="This node" actions={managed && state === VpnState.ON && signInEndTime && !runId && <ChangeButton word="Renew" subject="the sign-in" change={{ case: 'renewVpn', value: {} }} />}>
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
                {account && account !== own && <span className="text-bone-3 block">{account}</span>}
              </span>
            ),
          },
          { title: 'Address', cell: ({ address }) => <span className="type-mono">{address}</span> },
          { title: 'System', wide: true, cell: ({ system }) => systems[system] ?? system },
          {
            title: 'State',
            cell: ({ online, lastTime }) => (online ? <Status mark="good">online</Status> : <Status mark="off">{lastTime ? `last online ${when(lastTime)}` : 'offline'}</Status>),
          },
        ]}
      />
      {devices.some(({ system }) => system === 'linux') && (
        <CopyText title="Linux uses the route to the apps only after this command, once on each device." label="the command" text="sudo tailscale set --accept-routes" />
      )}
    </Section>
  )
}
