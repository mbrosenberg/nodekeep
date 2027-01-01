import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { ReactNode } from 'react'
import { type GetVpnResponse, type VpnDevice, VpnState } from '../gen/nodekeep/v1/vpn_pb'
import { ChangeButton, ServerLink } from '../ui/action'
import { CopyButton, CopyText } from '../ui/copy-text'
import { count, when } from '../ui/format'
import { RunLink } from '../ui/live'
import type { MarkKind } from '../ui/mark'
import { Menu } from '../ui/menu'
import { Empty, Facts, Line, Load, LongName, Note, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { useNow } from '../ui/use-now'
import { NetworkFrame } from './network'
import { useVpn } from './use-vpn'
import { vpnStates } from './vpn-state'

const machines = 'https://login.tailscale.com/admin/machines'
const dns = 'https://login.tailscale.com/admin/dns'

export function VpnPage() {
  const vpn = useVpn()
  const { data } = vpn
  return (
    <NetworkFrame tab="VPN" text={data && <Summary vpn={data} />} actions={data?.managed && !data.runId && <Changes vpn={data} />}>
      <Load from={vpn}>
        {(data) => (
          <>
            <Advice vpn={data} />
            {data.name && <ThisNode vpn={data} />}
            {data.state === VpnState.ON && <Devices devices={data.devices} account={data.account} />}
          </>
        )}
      </Load>
    </NetworkFrame>
  )
}

const marks: Partial<Record<VpnState, MarkKind>> = { [VpnState.ON]: 'good', [VpnState.BROKEN]: 'wrong', [VpnState.SIGNED_OUT]: 'look', [VpnState.UNAPPROVED]: 'look', [VpnState.CONNECTING]: 'running' }

function Summary({ vpn: { state, devices } }: { vpn: GetVpnResponse }) {
  if (state === VpnState.ON) {
    return (
      <Line mark="good">
        <span className="text-bone-1 font-medium">On</span>, with Tailscale. {count(devices.length, 'device')}.
      </Line>
    )
  }
  return <Line mark={marks[state] ?? 'off'}>{vpnStates[state]} Your devices reach the node only at home.</Line>
}

function Changes({ vpn: { state, signInEndTime, signInEndsSoon } }: { vpn: GetVpnResponse }) {
  return (
    <>
      {(state === VpnState.ON || state === VpnState.CONNECTING) && <ChangeButton word="Turn off" subject="the VPN" kind="plain" change={{ case: 'setVpn', value: { on: false } }} />}
      {state === VpnState.ON && signInEndTime && <ChangeButton word="Renew" subject="the sign-in" kind={signInEndsSoon ? 'filled' : 'outlined'} change={{ case: 'renewVpn', value: {} }} />}
      <Menu label="the VPN">
        <ChangeButton word="Remove" subject="the VPN" change={{ case: 'removeVpn', value: {} }} />
      </Menu>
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
      <Note mark="none" title="The VPN is changing" action={<RunLink id={runId}>Show what happens</RunLink>}>
        The run may wait for you to sign the node in.
      </Note>
    )
  }
  if (state === VpnState.MISSING) {
    return (
      <Empty action={<ChangeButton word="Turn on" subject="the VPN" change={on} kind="filled" />}>
        With Tailscale, they reach your apps from anywhere, and your router needs no open port. A free account of Tailscale is enough.
      </Empty>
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
          Nodekeep starts it again.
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
        <Empty action={<ChangeButton word="Turn on" subject="the VPN" change={on} kind="filled" />}>{vpn.signInEndTime && timestampMs(vpn.signInEndTime) < now ? 'The sign-in of the node has ended, so somebody has to sign it in again.' : 'The node stays signed in.'}</Empty>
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

function ThisNode({ vpn: { name, address, account, network, signInEndTime, signInEndsSoon } }: { vpn: GetVpnResponse }) {
  const now = useNow(true)
  const ended = signInEndTime && timestampMs(signInEndTime) < now
  const facts: [string, ReactNode][] = [
    ['Signed in as', account],
    [ended ? 'Ended' : 'Ends', signInEndTime && (signInEndsSoon ? <Status mark="look">{when(signInEndTime)}</Status> : when(signInEndTime))],
    ['Name', <LongName>{name}</LongName>],
    ['Address', address && <LongName>{address}</LongName>],
    // Without a name of its own, the network has that of the account.
    ['Network', network !== account && network],
  ]
  return (
    <Section title="This node">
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
            width: 320,
            cell: ({ name, account }) => (
              <>
                <span className="type-name break-words">{name}</span>
                {account && account !== own && <span className="second-line break-words">{account}</span>}
              </>
            ),
          },
          { title: 'Address', width: 240, cell: ({ address }) => <span className="type-mono text-bone-2">{address}</span> },
          { title: 'System', width: 160, rank: 3, cell: ({ system }) => systems[system] ?? system },
          {
            title: 'State',
            width: 260,
            stack: 'line',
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
