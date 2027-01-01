import { create } from '@bufbuild/protobuf'
import { Outlet } from '@tanstack/react-router'
import { type ReactNode, useMemo } from 'react'
import { type GetNodeResponse, NodeAddressingSchema, type NodeNetwork, type NodeUser, type SshKey } from '../gen/nodekeep/v1/node_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { SelectField, TextField } from '../ui/form'
import { PanelForm } from '../ui/panel-form'
import { Facts, Load, Note, Section } from '../ui/parts'
import { Table } from '../ui/table'
import { useForm } from '../ui/propose'
import { NodeFrame } from './node-frame'
import { RestartNode } from './restart-note'
import { useNode } from './use-node'

export function SystemPage() {
  return (
    <NodeFrame tab="System">
      <Load from={useNode()}>
        {(node) => (
          <>
            <NameAndTime node={node} />
            {node.network && <Address network={node.network} />}
            <SignIns node={node} />
          </>
        )}
      </Load>
      <Outlet />
    </NodeFrame>
  )
}

function NameAndTime({ node: { hostName, timeZone } }: { node: GetNodeResponse }) {
  return (
    <Section title="Name and time" actions={<ButtonLink word="Change" label="Change the name and the time zone" to="/nodes/system/name" resetScroll={false} />}>
      <Facts
        facts={[
          ['Name', hostName],
          ['Time zone', titleOfZone(timeZone)],
        ]}
      />
    </Section>
  )
}

const titleOfZone = (zone: string) => zone.replaceAll('_', ' ')

export function NamePanel() {
  const node = useNode().data
  return node && <NameForm node={node} />
}

function NameForm({ node }: { node: GetNodeResponse }) {
  const { draft, change, savedBy, failed } = useDraft('name and time', { name: node.hostName, zone: node.timeZone })
  const { name, zone } = draft
  const form = useForm({ to: '/nodes/system' }, { savedBy, failed }, 'Save')
  // The browser does not have to know the one of today.
  const zones = useMemo(() => [...new Set([...Intl.supportedValuesOf('timeZone'), 'UTC', node.timeZone])].sort().map((zone): [string, string] => [zone, titleOfZone(zone)]), [node.timeZone])
  return (
    <PanelForm title="Name and time" form={form} onSubmit={() => form.propose.mutate({ case: 'changeNode', value: { hostName: name, timeZone: zone } })}>
      <TextField title="Name" value={name} onChange={(name) => change({ name })} required hint="Your router and other devices show it" />
      <SelectField title="Time zone" value={zone} onChange={(zone) => change({ zone })} options={zones} />
    </PanelForm>
  )
}

const mono = (text?: string) => <span className="type-mono">{text || 'None'}</span>

function Address({ network: { now, next, blocked, interface: name } }: { network: NodeNetwork }) {
  const facts: [string, ReactNode][] = [
    ['Address', mono(now?.address)],
    ['Comes from', now?.automatic ? 'The router' : 'This node, where it is fixed'],
    ['Router', mono(now?.router)],
    ['Interface', mono(name)],
  ]
  if (blocked) facts.push(['Change it', blocked])
  return (
    <Section title="Address at home" actions={!blocked && !next && <ButtonLink word="Change" label="Change the address of the node" to="/nodes/system/address" resetScroll={false} />}>
      {!blocked && next && (
        <Note
          mark="look"
          title={next.automatic ? 'The router decides about the address after the next restart' : `The address after the next restart is ${next.address}`}
          action={
            <>
              <ChangeButton word="Go back" subject={`to ${now?.address}`} change={{ case: 'changeNodeAddress', value: { addressing: now } }} />
              <RestartNode />
            </>
          }
        >
          Until then, {now?.address} works too, but not as a DNS server. If the node does not reach the router afterwards, it goes back by itself.
        </Note>
      )}
      <Facts facts={facts} />
    </Section>
  )
}

export function AddressPanel() {
  const network = useNode().data?.network
  return network && <AddressForm network={network} />
}

function AddressForm({ network: { now } }: { network: NodeNetwork }) {
  const { draft, change, savedBy, failed } = useDraft('network', { fixed: !now?.automatic, address: now?.address ?? '', router: now?.router ?? '' })
  const { fixed, address, router } = draft
  const form = useForm({ to: '/nodes/system' }, { savedBy, failed }, 'Save')
  return (
    <PanelForm title="Address at home" form={form} onSubmit={() => form.propose.mutate({ case: 'changeNodeAddress', value: { addressing: create(NodeAddressingSchema, fixed ? { address, router } : { automatic: true }) } })}>
      <SelectField
        title="Address"
        value={fixed ? 'fixed' : 'automatic'}
        onChange={(value) => change({ fixed: value === 'fixed' })}
        options={[
          ['automatic', 'From the router'],
          ['fixed', 'Fixed'],
        ]}
      />
      {fixed && (
        <>
          <TextField title="IPv4 address" value={address} onChange={(address) => change({ address })} required mono hint="With the length of the network, such as /24" />
          <TextField title="Router" value={router} onChange={(router) => change({ router })} required mono />
        </>
      )}
      <p className="text-bone-3">It changes with the next restart of the node. If the node does not reach the router then, it goes back by itself.</p>
    </PanelForm>
  )
}

function SignIns({ node }: { node: GetNodeResponse }) {
  // A user without a key has a row too, and so do keys that nobody can read.
  const rows = node.users.flatMap((user): { user: NodeUser; key?: SshKey }[] => [...user.keys.map((key) => ({ user, key })), ...(user.keys.length === 0 || user.unreadable ? [{ user }] : [])])
  return (
    <Section title="Who can sign in over SSH" note={<span className="max-md:hidden">For emergencies</span>} actions={<ButtonLink word="Add key" to="/nodes/system/add-key" resetScroll={false} />}>
      <Table
        label="Keys"
        compact
        rows={rows}
        rowKey={({ user, key }) => user.name + (key?.fingerprint ?? '')}
        empty="Nobody has an account."
        columns={[
          { title: 'User', cell: ({ user }) => user.name },
          { title: 'May', cell: ({ user }) => (user.admin ? 'change everything' : 'only use the node') },
          { title: 'Key', cell: ({ user, key }) => (key ? key.comment || key.type : <span className="text-bone-3">{user.unreadable ? 'cannot be read' : 'no key'}</span>) },
          { title: 'Fingerprint', rank: 3, cell: ({ key }) => <span className="type-mono text-bone-3 break-all">{key?.fingerprint}</span> },
          {
            title: '',
            cell: ({ user, key }) =>
              key && (
                <Actions>
                  <ChangeButton word="Remove" subject={`the key ${key.comment || key.fingerprint} of ${user.name}`} change={{ case: 'removeSshKey', value: { user: user.name, fingerprint: key.fingerprint } }} />
                </Actions>
              ),
          },
        ]}
      />
    </Section>
  )
}

export function AddKey() {
  const node = useNode().data
  return node && <KeyForm node={node} />
}

function KeyForm({ node }: { node: GetNodeResponse }) {
  const { draft, change, savedBy, failed } = useDraft('key', { user: '', key: '' })
  const { key } = draft
  // Root usually cannot sign in over SSH.
  const user = (node.users.find(({ name }) => name === draft.user) ?? node.users.find(({ name }) => name !== 'root'))?.name ?? 'root'
  const form = useForm({ to: '/nodes/system' }, { savedBy, failed }, 'Add key')
  return (
    <PanelForm title="Add key" form={form} onSubmit={() => form.propose.mutate({ case: 'addSshKey', value: { user, publicKey: key } })}>
      <SelectField title="User" value={user} onChange={(user) => change({ user })} options={node.users.map(({ name }) => [name, name])} />
      <TextField title="Public key" value={key} onChange={(key) => change({ key })} required placeholder="ssh-ed25519 AAAA… alex@laptop" hint="The one line of a file that ends with .pub" />
    </PanelForm>
  )
}
