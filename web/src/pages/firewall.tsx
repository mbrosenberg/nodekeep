import { type Timestamp, timestampFromDate, timestampMs } from '@bufbuild/protobuf/wkt'
import { Link, Outlet, useSearch } from '@tanstack/react-router'
import { AttackKind, type Attacker, type FirewallRule, FirewallSource, type GetFirewallResponse, type OpenPort, PortProtocol, type RefusedVisitor } from '../gen/nodekeep/v1/firewall_pb'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, Fields, SelectField, TextField, Toggle } from '../ui/form'
import { when } from '../ui/format'
import { InPanel, PanelForm } from '../ui/panel-form'
import { Empty, Load, Note, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { useForm } from '../ui/propose'
import { useLeave } from '../ui/way-back'
import { NetworkFrame } from './network'
import { useFirewall } from './use-firewall'

const protocols: Record<PortProtocol, string> = { [PortProtocol.UNSPECIFIED]: 'TCP and UDP', [PortProtocol.TCP]: 'TCP', [PortProtocol.UDP]: 'UDP' }

const sources = {
  [FirewallSource.HOME]: 'Devices at home',
  [FirewallSource.EVERYONE]: 'Everyone',
  [FirewallSource.ADDRESS]: 'One address or network',
  [FirewallSource.CONTAINERS]: 'Containers of this node',
}

const whoOf = (rule: FirewallRule) => (rule.source === FirewallSource.ADDRESS || rule.source === FirewallSource.UNSPECIFIED ? rule.address : sources[rule.source])

export function FirewallPage() {
  const firewall = useFirewall()
  const on = firewall.data?.on
  return (
    <NetworkFrame
      tab="Firewall"
      text={on !== undefined && `The firewall is ${on ? 'on' : 'off'}. It decides who reaches which port of this node.`}
      actions={
        <>
          {on && <ChangeButton word="Turn off" subject="the firewall" change={{ case: 'setFirewall', value: { on: false } }} />}
          <ButtonLink word="Add rule" to="/network/firewall/rule" resetScroll={false} />
        </>
      }
    >
      <Load from={firewall}>
        {(data) => (
          <>
            {!data.on && (
              <Note title="Everyone in your network reaches every port of this node" action={<ChangeButton word="Turn on" subject="the firewall" change={{ case: 'setFirewall', value: { on: true } }} />}>
                With the firewall, only the ports below that a rule allows stay open.{data.others.length > 0 && ` Nodekeep turns ${data.others.join(' and ')} off then.`}
              </Note>
            )}
            <Rules rules={data.rules} />
            <Ports ports={data.ports} on={data.on} />
            <Attackers data={data} />
            <ClosedPorts data={data} />
          </>
        )}
      </Load>
      <Outlet />
    </NetworkFrame>
  )
}

function Rules({ rules }: { rules: FirewallRule[] }) {
  return (
    <Section title="Rules" note="What no rule allows stays out">
      <Table
        label="Rules"
        rows={rules}
        rowKey={(rule) => rule.id}
        empty="There is none."
        columns={[
          {
            title: 'Rule',
            cell: (rule) => (
              <>
                {rule.own ? (
                  rule.title
                ) : (
                  <Link to="/network/firewall/rule" search={{ id: rule.id }} resetScroll={false} className="link">
                    {rule.title}
                  </Link>
                )}
                {rule.endTime && <span className="text-bone-3 block">until {when(rule.endTime)}</span>}
              </>
            ),
          },
          { title: 'Ports', cell: (rule) => <span className="type-mono">{`${rule.ports || 'all'}${rule.protocol ? ` ${protocols[rule.protocol]}` : ''}`}</span> },
          { title: 'Who', cell: (rule) => <span className="break-all">{whoOf(rule)}</span> },
          { title: 'State', stack: 'side', cell: (rule) => (rule.block ? <Status mark="off">blocked</Status> : <Status mark="good">allowed</Status>) },
          { title: 'Connections', rank: 3, cell: (rule) => (rule.block ? '' : String(rule.connections)) },
          {
            title: '',
            cell: (rule) =>
              rule.own ? (
                <span className="text-bone-3 flex min-h-7 items-center">Nodekeep needs it</span>
              ) : (
                <Actions about={{ kind: SubjectKind.FIREWALL_RULE, name: rule.id }} of={rule.title} more={<ChangeButton word="Remove" subject={rule.title} change={{ case: 'removeFirewallRule', value: { id: rule.id } }} />}>
                  <ButtonLink word="Change" label={`Change ${rule.title}`} to="/network/firewall/rule" search={{ id: rule.id }} resetScroll={false} />
                </Actions>
              ),
          },
        ]}
      />
    </Section>
  )
}

function Ports({ ports, on }: { ports: OpenPort[]; on: boolean }) {
  return (
    <Section title="Open ports" note="Where containers and programs of this node wait for other devices">
      <Table
        label="Open ports"
        rows={ports}
        rowKey={(open) => `${open.port} ${open.protocol} ${open.owner}`}
        empty="There is none."
        columns={[
          { title: 'Port', cell: (open) => <span className="type-mono">{`${open.port} ${protocols[open.protocol]}`}</span> },
          {
            title: 'Belongs to',
            cell: (open) =>
              open.container ? (
                <Link to="/containers/$name" params={{ name: open.owner }} className="link">
                  {open.owner}
                </Link>
              ) : (
                open.owner || 'A program'
              ),
          },
          {
            title: 'State',
            stack: 'side',
            cell: ({ allowedBy }) =>
              allowedBy.length > 0 ? <Status mark="good">{allowedBy.join(', ')}</Status> : on ? <Status mark="off">closed</Status> : <Status mark="look">open for everyone</Status>,
          },
          {
            title: '',
            cell: (open) =>
              open.allowedBy.length === 0 && (
                <Actions>
                  <ButtonLink word="Allow" label={`Allow port ${open.port}`} to="/network/firewall/rule" search={{ title: open.owner, ports: String(open.port), protocol: open.protocol || undefined }} resetScroll={false} />
                </Actions>
              ),
          },
        ]}
      />
    </Section>
  )
}

/** What somebody has done, before "at" and an address. */
const attacks: Record<AttackKind, string> = {
  [AttackKind.UNSPECIFIED]: 'Attacked an app',
  [AttackKind.GUESS]: 'Guessed passwords',
  [AttackKind.PROBE]: 'Looked for gaps',
  [AttackKind.FLOOD]: 'Sent too many requests',
}

function Attackers({ data: { on, blocksAttackers, attackers } }: { data: GetFirewallResponse }) {
  return (
    <Section
      id="blocked"
      title="Attackers"
      note="Who attacks an app from the internet reaches nothing here for a day"
      actions={on && <ChangeButton word={blocksAttackers ? 'Turn off' : 'Turn on'} subject="the blocking of attackers" change={{ case: 'setAttackerBlocking', value: { on: !blocksAttackers } }} />}
    >
      <Table<Attacker>
        label="Attackers"
        rows={attackers}
        rowKey={({ address }) => address}
        empty={!on ? 'The firewall is off, so nobody is blocked.' : blocksAttackers ? 'Nobody is blocked.' : 'Attackers are not blocked.'}
        columns={[
          { title: 'Address', cell: ({ address }) => <span className="type-mono">{address}</span> },
          { title: 'Why', cell: ({ kind, host }) => <span className="break-words">{host ? `${attacks[kind]} at ${host}` : attacks[kind]}</span> },
          { title: 'Attempts since', rank: 3, cell: ({ attempts }) => String(attempts) },
          { title: 'Until', cell: ({ endTime }) => endTime && when(endTime) },
          {
            title: '',
            cell: ({ address }) => (
              <Actions>
                <ChangeButton word="Unblock" subject={address} change={{ case: 'unblockAttacker', value: { address } }} />
              </Actions>
            ),
          },
        ]}
      />
    </Section>
  )
}

function ClosedPorts({ data }: { data: GetFirewallResponse }) {
  return (
    <Section title="Closed ports" note="Who tried it within a day, and no rule allows it">
      <Table<RefusedVisitor>
        label="Closed ports"
        rows={data.refused}
        rowKey={({ address, port, protocol }) => `${address} ${port} ${protocol}`}
        empty={data.on ? 'Nobody was blocked.' : 'The firewall is off.'}
        columns={[
          { title: 'Address', cell: ({ address }) => <span className="type-mono break-all">{address}</span> },
          { title: 'Port', cell: ({ port, protocol }) => <span className="type-mono">{`${port} ${protocols[protocol]}`}</span> },
          { title: 'Attempts', rank: 3, cell: ({ attempts }) => String(attempts) },
          { title: 'Last', cell: ({ lastTime }) => lastTime && when(lastTime) },
          {
            title: '',
            cell: ({ address, port, protocol }) => (
              <Actions of={address} more={<ButtonLink word="Block" label={`Block ${address}`} to="/network/firewall/rule" search={{ title: `Block ${address}`, address, block: true }} resetScroll={false} />}>
                <ButtonLink
                  word="Allow"
                  label={`Allow ${address} at port ${port}`}
                  to="/network/firewall/rule"
                  search={{ title: `Port ${port} for ${address}`, ports: String(port), protocol: protocol || undefined, address }}
                  resetScroll={false}
                />
              </Actions>
            ),
          },
        ]}
      />
    </Section>
  )
}

/** Adds a rule, or changes one. */
export function RulePanel() {
  const { id, title, ports, protocol, address, block } = useSearch({ from: '/network/firewall/rule' })
  const suggested = { title, ports, protocol, address, block, source: address ? FirewallSource.ADDRESS : FirewallSource.HOME }
  const firewall = useFirewall(Boolean(id))
  const rule = firewall.data?.rules.find((rule) => rule.id === id && !rule.own)
  const leave = useLeave({ to: '/network/firewall' })
  if (!id) return <RuleForm key={JSON.stringify(suggested)} suggested={suggested} />
  if (rule) return <RuleForm key={contentOf(rule)} id={id} suggested={rule} />
  return (
    <InPanel title="Change rule" leave={leave}>
      <Load from={firewall}>{() => <Empty>There is no such rule of yours.</Empty>}</Load>
    </InPanel>
  )
}

/** What a user can change of a rule, unlike the number of its connections. */
const contentOf = ({ id, title, ports, protocol, source, address, block, limited, endTime }: FirewallRule) =>
  JSON.stringify([id, title, ports, protocol, source, address, block, limited, endTime && timestampMs(endTime)])

const stays = 'stays'
const ends = 'ends'
const lifetimes: [string, string][] = [
  [stays, 'It stays'],
  ['1', 'After an hour'],
  ['24', 'After a day'],
  ['168', 'After a week'],
]

function RuleForm({ id, suggested }: { id?: string; suggested: Partial<FirewallRule> & Pick<FirewallRule, 'source'> }) {
  const { endTime } = suggested
  const { draft, change, savedBy, failed } = useDraft('rule', {
    title: suggested.title ?? '',
    ports: suggested.ports ?? '',
    protocol: suggested.protocol ?? PortProtocol.UNSPECIFIED,
    source: suggested.source,
    address: suggested.address ?? '',
    block: suggested.block ?? false,
    limited: suggested.limited ?? false,
    lifetime: endTime ? ends : stays,
  })
  const { title, ports, protocol, source, address, block, limited, lifetime } = draft
  const form = useForm({ to: '/network/firewall' }, { savedBy, failed }, id ? 'Save' : 'Add rule')
  const single = source === FirewallSource.ADDRESS
  return (
    <PanelForm
      title={id ? `Change ${suggested.title}` : 'Add rule'}
      form={form}
      onSubmit={() => {
        const rule = { id, title, ports, protocol, source, address: single ? address : '', block, limited: limited && !block, endTime: endOf(lifetime, endTime) }
        form.propose.mutate({ case: 'saveFirewallRule', value: { rule } })
      }}
    >
      <Choice
        label="What the rule does"
        value={block ? 'block' : 'allow'}
        onChange={(value) => {
          change({ block: value === 'block' })
          if (value === 'block' && source === FirewallSource.CONTAINERS) change({ source: FirewallSource.ADDRESS })
        }}
        options={[
          { value: 'allow', title: 'Allow', text: 'Lets connections in.' },
          { value: 'block', title: 'Block', text: 'Keeps connections out, even if another rule allows them.' },
        ]}
      />
      <Fields>
        <TextField title="Name" value={title} onChange={(title) => change({ title })} placeholder="Printer" required />
        <TextField title="Ports" value={ports} onChange={(ports) => change({ ports })} placeholder="8080, 9000-9010" required={!single} hint={single ? 'Empty for all of them' : undefined} />
        <SelectField title="Protocol" value={String(protocol)} onChange={(value) => change({ protocol: Number(value) as PortProtocol })} options={Object.entries(protocols)} />
        <SelectField
          title="Who"
          value={String(source)}
          onChange={(value) => change({ source: Number(value) as FirewallSource })}
          options={Object.entries(sources).filter(([value]) => !block || value !== String(FirewallSource.CONTAINERS))}
        />
        {single && <TextField title="Address" value={address} onChange={(address) => change({ address })} placeholder="192.168.1.40 or 10.8.0.0/24" required />}
        <SelectField title="End" value={lifetime} onChange={(lifetime) => change({ lifetime })} options={endTime ? [[ends, when(endTime)], ...lifetimes] : lifetimes} />
      </Fields>
      {!block && (
        <Toggle title="Slow down who tries it again and again" text="An address that connects many times in a short while has to wait. This helps against guessed passwords." checked={limited} onChange={(limited) => change({ limited })} />
      )}
    </PanelForm>
  )
}

function endOf(lifetime: string, before?: Timestamp): Timestamp | undefined {
  if (lifetime === stays) return undefined
  if (lifetime === ends) return before
  return timestampFromDate(new Date(Date.now() + Number(lifetime) * 3_600_000))
}
