import { create } from '@bufbuild/protobuf'
import { type FormEvent, useMemo } from 'react'
import { type GetNodeResponse, NodeAddressingSchema, type NodeNetwork, type NodeUser, type SshKey } from '../gen/nodekeep/v1/node_pb'
import { Actions, Button, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, SelectField, TextField } from '../ui/form'
import { Facts, Load, Note, Page, Section, Table } from '../ui/parts'
import { useForm, usePropose } from '../ui/propose'
import { NodeFrame } from './node'
import { RestartNode } from './restart-note'
import { useNode } from './use-node'

export function SystemPage() {
  return (
    <NodeFrame tab="System">
      <Load from={useNode()}>
        {(node) => (
          <>
            <div className="grid items-start gap-10 lg:grid-cols-2">
              <NameAndTime key={`${node.hostName} ${node.timeZone}`} node={node} />
              {node.network && <Network key={JSON.stringify([node.network.now, node.network.next])} network={node.network} />}
            </div>
            <SignIns node={node} />
          </>
        )}
      </Load>
    </NodeFrame>
  )
}

function NameAndTime({ node }: { node: GetNodeResponse }) {
  const { draft, change, savedBy } = useDraft('name and time', { name: node.hostName, zone: node.timeZone })
  const { name, zone } = draft
  const propose = usePropose(undefined, savedBy)
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'changeNode', value: { hostName: name, timeZone: zone } })
  }
  // The browser does not have to know the one of today.
  const zones = useMemo(() => [...new Set([...Intl.supportedValuesOf('timeZone'), 'UTC', node.timeZone])].sort().map((zone): [string, string] => [zone, zone.replaceAll('_', ' ')]), [node.timeZone])
  return (
    <Section title="Name and time">
      <form onSubmit={save} className="flex flex-col gap-4">
        <Fields>
          <TextField title="Name" value={name} onChange={(name) => change({ name })} required hint="Your router and other devices show it" />
          <SelectField title="Time zone" value={zone} onChange={(zone) => change({ zone })} options={zones} />
        </Fields>
        <Button word="Save" label="Save name and time" submit className="self-start" disabled={propose.isPending} />
      </form>
    </Section>
  )
}

function Network({ network }: { network: NodeNetwork }) {
  const { now, next, blocked } = network
  return (
    <Section title="Network at home">
      {blocked && <Facts facts={[['Address', now?.address], ['Router', now?.router], ['Change it', blocked]]} />}
      {!blocked && !next && <NetworkForm network={network} />}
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
    </Section>
  )
}

function NetworkForm({ network: { now, interface: name } }: { network: NodeNetwork }) {
  const { draft, change, savedBy } = useDraft('network', { fixed: !now?.automatic, address: now?.address ?? '', router: now?.router ?? '' })
  const { fixed, address, router } = draft
  const propose = usePropose(undefined, savedBy)
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'changeNodeAddress', value: { addressing: create(NodeAddressingSchema, fixed ? { address, router } : { automatic: true }) } })
  }
  return (
    <form onSubmit={save} className="flex flex-col gap-4">
      <Fields>
        <SelectField
          title="Address"
          value={fixed ? 'fixed' : 'automatic'}
          onChange={(value) => change({ fixed: value === 'fixed' })}
          options={[
            ['automatic', 'From the router'],
            ['fixed', 'Fixed'],
          ]}
        />
        {fixed ? (
          <>
            <TextField title="IPv4 address" value={address} onChange={(address) => change({ address })} required hint="With the length of the network, such as /24" />
            <TextField title="Router" value={router} onChange={(router) => change({ router })} required />
          </>
        ) : (
          <p className="type-sentence text-bone-2 self-end pb-2">
            {now?.address} today, over {name}
          </p>
        )}
      </Fields>
      <Button word="Save" label="Save network" submit className="self-start" disabled={propose.isPending} />
    </form>
  )
}

function SignIns({ node }: { node: GetNodeResponse }) {
  // A user without a key has a row too, and so do keys that nobody can read.
  const rows = node.users.flatMap((user): { user: NodeUser; key?: SshKey }[] => [...user.keys.map((key) => ({ user, key })), ...(user.keys.length === 0 || user.unreadable ? [{ user }] : [])])
  return (
    <Section title="Who can sign in over SSH" note="For emergencies" actions={<ButtonLink word="Add key" to="/nodes/add-key" />}>
      <Table
        label="Keys"
        rows={rows}
        rowKey={({ user, key }) => user.name + (key?.fingerprint ?? '')}
        empty="Nobody has an account."
        columns={[
          { title: 'User', cell: ({ user }) => user.name },
          { title: 'May', cell: ({ user }) => (user.admin ? 'change everything' : 'only use the node') },
          { title: 'Key', cell: ({ user, key }) => (key ? key.comment || key.type : <span className="text-bone-3">{user.unreadable ? 'cannot be read' : 'no key'}</span>) },
          { title: 'Fingerprint', wide: true, cell: ({ key }) => <span className="type-mono text-bone-3 break-all">{key?.fingerprint}</span> },
          {
            title: '',
            cell: ({ user, key }) =>
              key && (
                <Actions>
                  <ChangeButton compact word="Remove" subject={`the key ${key.comment || key.fingerprint} of ${user.name}`} change={{ case: 'removeSshKey', value: { user: user.name, fingerprint: key.fingerprint } }} />
                </Actions>
              ),
          },
        ]}
      />
    </Section>
  )
}

export function AddKeyPage() {
  return (
    <Page title="Add key" path={[{ title: 'Nodes', link: { to: '/nodes' } }, { title: 'System', link: { to: '/nodes/system' } }]}>
      <Load from={useNode()}>{(node) => <KeyForm node={node} />}</Load>
    </Page>
  )
}

function KeyForm({ node }: { node: GetNodeResponse }) {
  const { draft, change, savedBy } = useDraft('key', { user: '', key: '' })
  const { key } = draft
  // Root usually cannot sign in over SSH.
  const user = (node.users.find(({ name }) => name === draft.user) ?? node.users.find(({ name }) => name !== 'root'))?.name ?? 'root'
  const { propose } = useForm({ to: '/nodes/system' }, savedBy)
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'addSshKey', value: { user, publicKey: key } })
  }
  return (
    <form onSubmit={save} className="flex max-w-2xl flex-col gap-4">
      <Fields>
        <SelectField title="User" value={user} onChange={(user) => change({ user })} options={node.users.map(({ name }) => [name, name])} />
        <TextField title="Public key" value={key} onChange={(key) => change({ key })} required placeholder="ssh-ed25519 AAAA… alex@laptop" hint="The one line of a file that ends with .pub" />
      </Fields>
      <Button word="Save" submit className="self-start" disabled={propose.isPending} />
    </form>
  )
}
