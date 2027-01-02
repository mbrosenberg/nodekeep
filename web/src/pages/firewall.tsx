import { Link, Outlet } from '@tanstack/react-router'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { AttackKind, type Attacker, type FirewallRule, FirewallSource, type GetFirewallResponse, type OpenPort, type RefusedVisitor } from '../gen/nodekeep/v1/firewall_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { ColumnsChart } from '../ui/columns-chart'
import { listOf, number, when } from '../ui/format'
import { Item, Line, Load, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { blockOf, joinPorts, type OpenPorts, portsInText, titleOfBlock } from './firewall-rows'
import { FormLink, NetworkFrame } from './network'
import { useFirewall } from './use-firewall'
import { useSession } from './use-session'

export function FirewallPage() {
  const firewall = useFirewall()
  const { on, others = [] } = firewall.data ?? {}
  return (
    <NetworkFrame
      tab="Firewall"
      text={
        on === undefined ? undefined : on ? (
          <Line mark="good">
            <span className="text-bone-1 font-medium">On.</span> What no rule allows stays out.
          </Line>
        ) : (
          <Line mark="look">
            <span className="text-bone-1 font-medium">Off.</span> Everyone in your network reaches every port of this node.
            {others.length > 0 && ` Nodekeep turns ${listOf(others)} off when its own firewall is on.`}
          </Line>
        )
      }
      actions={
        <>
          {on && <ChangeButton word="Turn off" subject="the firewall" change={{ case: 'setFirewall', value: { on: false } }} kind="plain" />}
          <FormLink word="Add rule" kind={on ? 'filled' : 'outlined'} to="/network/firewall/rule" />
          {on === false && <ChangeButton word="Turn on" subject="the firewall" change={{ case: 'setFirewall', value: { on: true } }} />}
        </>
      }
    >
      <Load from={firewall}>
        {(data) => (
          <>
            <Rules rules={data.rules} attackers={data.attackers} />
            <Ports ports={data.ports} on={data.on} />
            <Blocked data={data} />
          </>
        )}
      </Load>
      <Outlet />
    </NetworkFrame>
  )
}

/** What somebody has done, before "at" and an address. */
const attacks: Record<AttackKind, string> = {
  [AttackKind.UNSPECIFIED]: 'Attacked an app',
  [AttackKind.GUESS]: 'Guessed passwords',
  [AttackKind.PROBE]: 'Looked for gaps',
  [AttackKind.FLOOD]: 'Sent too many requests',
}

/** A rule, or an attacker whom Nodekeep keeps out for a while. */
type Row = { rule: FirewallRule; attacker?: never } | { attacker: Attacker; rule?: never }

const Name = ({ word, address }: { word?: string; address?: string }) => (
  <span className="type-name break-words">
    {word}
    {address && <span className="type-mono font-normal"> {address}</span>}
  </span>
)

function RuleName({ rule, attacker }: Row) {
  if (attacker) {
    const { address, kind, host } = attacker
    return (
      <>
        <Name word="Blocked" address={address} />
        <span className="second-line break-words">{host ? `${attacks[kind]} at ${host}` : attacks[kind]}</span>
      </>
    )
  }
  const { title, source, address, block, ports, protocol } = rule
  return (
    <>
      {address && block && title === titleOfBlock(source, address) ? <Name word="Blocked" address={address} /> : <Name word={title} />}
      <span className={`text-bone-3 mt-0.5 block ${ports || protocol ? 'type-mono-small leading-4!' : 'type-small'}`}>{ports || protocol ? portsInText(ports || 'all', protocol) : 'All ports'}</span>
    </>
  )
}

const people: Partial<Record<FirewallSource, string>> = { [FirewallSource.HOME]: 'Devices at home', [FirewallSource.EVERYONE]: 'Everyone', [FirewallSource.CONTAINERS]: 'Containers of this node' }

function Who({ rule, attacker }: Row) {
  const end = (attacker ?? rule).endTime
  const until = end && <span className="second-line">until {when(end)}</span>
  if (attacker) {
    return (
      <>
        Kept out
        {until}
      </>
    )
  }
  const { source, address, block, title } = rule
  const who = people[source]
  // Nodekeep writes the name of a service there, and a user an address.
  const isPlain = who !== undefined || !/^[\da-f.:/]+$/i.test(address)
  return (
    <>
      {block ? 'Kept out' : isPlain ? (who ?? address) : address.includes('/') ? 'One network' : 'One address'}
      {block && isPlain && <span className="second-line">{who ?? address}</span>}
      {!isPlain && title !== titleOfBlock(source, address) && <span className="type-mono-small text-bone-3 mt-0.5 block leading-4! break-words">{address}</span>}
      {until}
    </>
  )
}

function Rules({ rules, attackers }: { rules: FirewallRule[]; attackers: Attacker[] }) {
  return (
    // Messages about attackers lead here.
    <Section id="blocked" title="Rules">
      <Table<Row>
        label="Rules"
        rows={[...rules.map((rule): Row => ({ rule })), ...attackers.map((attacker): Row => ({ attacker }))]}
        rowKey={({ rule, attacker }) => (rule ? rule.id : `attacker ${attacker.address}`)}
        empty="There is none."
        columns={[
          { title: 'Rule', width: 400, cell: (row) => <RuleName {...row} /> },
          { title: 'Who', width: 260, stack: 'line', cell: (row) => <span className="text-bone-2"><Who {...row} /></span> },
          {
            title: 'Connections today',
            width: 180,
            align: 'right',
            cell: ({ rule, attacker }) => (
              <>
                {number(Number(rule ? rule.connectionsToday : attacker.attempts))}
                <span className="text-bone-3 @min-[640px]:hidden"> connections today</span>
              </>
            ),
          },
          { title: '', width: 200, cell: (row) => <RuleActions {...row} /> },
        ]}
      />
    </Section>
  )
}

/** Ends what keeps somebody out. */
const LetIn = ({ rule, attacker }: Row) =>
  attacker ? (
    <ChangeButton word="Unblock" subject={attacker.address} change={{ case: 'unblockAttacker', value: { address: attacker.address } }} />
  ) : (
    <ChangeButton word="Unblock" subject={rule.title.replace(/^Block /, '')} change={{ case: 'removeFirewallRule', value: { id: rule.id } }} />
  )

function RuleActions({ rule, attacker }: Row) {
  if (attacker) {
    return (
      <Actions>
        <LetIn attacker={attacker} />
      </Actions>
    )
  }
  const { id, title, own, block } = rule
  if (own) return <span className="type-small text-bone-3 block py-1.5 @min-[640px]:text-right">Nodekeep needs it</span>
  const change = <ButtonLink word="Change" label={`Change ${title}`} to="/network/firewall/rule" search={{ id }} resetScroll={false} />
  return (
    <Actions
      about={{ kind: SubjectKind.FIREWALL_RULE, name: id }}
      of={title}
      more={
        <>
          {change}
          {!block && <ChangeButton word="Remove" subject={title} change={{ case: 'removeFirewallRule', value: { id } }} />}
        </>
      }
    >
      {block && <LetIn rule={rule} />}
    </Actions>
  )
}

function Ports({ ports, on }: { ports: OpenPort[]; on: boolean }) {
  const node = useSession().data?.node?.name || 'this node'
  return (
    <Section title="Open ports" note={`What listens on ${node}`}>
      <Table<OpenPorts>
        label="Open ports"
        compact
        rows={joinPorts(ports)}
        rowKey={({ ports, protocol, owner, allowedBy }) => `${ports.join()} ${protocol} ${owner} ${allowedBy.join()}`}
        empty="There is none."
        columns={[
          { title: 'Port', width: 200, cell: ({ ports, protocol }) => <span className="type-mono">{portsInText(ports.join(', '), protocol)}</span> },
          {
            title: 'Program',
            width: 240,
            stack: 'side',
            cell: ({ owner, container }) =>
              container ? (
                <Link to="/containers/$name" params={{ name: owner }} className="target type-mono text-bone-2 decoration-bone-3 break-words underline-offset-3 hover:underline">
                  {owner}
                </Link>
              ) : owner ? (
                <span className="type-mono text-bone-2 break-words">{owner}</span>
              ) : (
                'A program'
              ),
          },
          {
            title: 'Rule',
            width: 400,
            stack: 'line',
            cell: ({ allowedBy }) => (allowedBy.length > 0 ? <span className="text-bone-2">{allowedBy.join(', ')}</span> : on ? <span className="text-bone-3">Closed by the firewall</span> : <Status mark="look">open for everyone</Status>),
          },
          {
            title: '',
            width: 100,
            cell: ({ ports, protocol, owner, allowedBy }) =>
              allowedBy.length === 0 && (
                <Actions>
                  <ButtonLink word="Allow" label={`Allow port ${ports.join(', ')}`} to="/network/firewall/rule" search={{ title: owner, ports: ports.join(', '), protocol: protocol || undefined }} resetScroll={false} />
                </Actions>
              ),
          },
        ]}
      />
    </Section>
  )
}

function Blocked({ data: { on, rules, attackers, blockedHours, blockedToday, blocksAttackers, refused } }: { data: GetFirewallResponse }) {
  return (
    <Section title="Blocked" note="What no rule allowed">
      {blockedHours.length > 0 && (
        <div className="plate p-4 md:p-6">
          <ColumnsChart title="Blocked connections" total={Number(blockedToday)} of="today" hours={blockedHours.flatMap(({ startTime, connections }) => (startTime ? [{ start: startTime, value: Number(connections) }] : []))} />
        </div>
      )}
      <Table<RefusedVisitor>
        label="Blocked"
        compact
        rows={refused}
        rowKey={({ address, port, protocol }) => `${address} ${port} ${protocol}`}
        empty={on ? 'Nobody was blocked in the last 24 hours.' : 'The firewall is off, so it blocks nobody.'}
        columns={[
          { title: 'Address', width: 300, cell: ({ address }) => <span className="type-mono break-words">{address}</span> },
          { title: 'Port', width: 180, cell: ({ port, protocol }) => <span className="type-mono text-bone-2">{portsInText(String(port), protocol)}</span> },
          { title: 'Tried', width: 100, align: 'right', cell: ({ attempts }) => <>{number(Number(attempts))}<span className="text-bone-3 @min-[640px]:hidden"> times</span></> },
          { title: 'Last', width: 260, cell: ({ lastTime }) => <span className="text-bone-2">{lastTime && when(lastTime)}</span> },
          {
            title: '',
            width: 110,
            cell: (visitor) => {
              const { address, port, protocol } = visitor
              const attacker = attackers.find((attacker) => attacker.address === address)
              const rule = blockOf(visitor, rules)
              if (attacker || rule) return <Actions>{attacker ? <LetIn attacker={attacker} /> : rule && <LetIn rule={rule} />}</Actions>
              return (
                <Actions
                  of={`${address} at port ${port}`}
                  more={
                    <>
                      <ButtonLink
                        word="Allow"
                        label={`Allow ${address} at port ${port}`}
                        to="/network/firewall/rule"
                        search={{ title: `Port ${port} for ${address}`, ports: String(port), protocol: protocol || undefined, address }}
                        resetScroll={false}
                      />
                      <ButtonLink word="Block" label={`Block ${address}`} to="/network/firewall/rule" search={{ address, block: true }} resetScroll={false} />
                    </>
                  }
                />
              )
            },
          },
        ]}
      />
      {on && (
        <Item
          title={blocksAttackers ? 'Who attacks an app from the internet is blocked for a day' : 'Who attacks an app from the internet is not blocked'}
          action={<ChangeButton word={blocksAttackers ? 'Turn off' : 'Turn on'} subject="the blocking of attackers" kind="outlined" change={{ case: 'setAttackerBlocking', value: { on: !blocksAttackers } }} />}
        >
          An attacker guesses passwords, looks for gaps, or sends far too many requests.
        </Item>
      )}
    </Section>
  )
}
