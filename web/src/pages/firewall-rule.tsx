import { type Timestamp, timestampFromDate, timestampMs } from '@bufbuild/protobuf/wkt'
import { useSearch } from '@tanstack/react-router'
import { type FirewallRule, FirewallSource, PortProtocol } from '../gen/nodekeep/v1/firewall_pb'
import { useDraft } from '../ui/draft'
import { Choice, type Option, SelectField, TextField, Toggle } from '../ui/form'
import { when } from '../ui/format'
import { Literals } from '../ui/literals'
import { InPanel, PanelForm } from '../ui/panel-form'
import { Empty, Load } from '../ui/parts'
import { useForm } from '../ui/propose'
import { useLeave } from '../ui/way-back'
import { titleOfBlock } from './firewall-rows'
import { useFirewall } from './use-firewall'
import { useNetwork } from './use-network'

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
  ['1', 'After an hour'],
  ['24', 'After a day'],
  ['168', 'After a week'],
  [stays, 'Never'],
]

const protocols: [string, string][] = [
  [String(PortProtocol.UNSPECIFIED), 'Both'],
  [String(PortProtocol.TCP), 'TCP'],
  [String(PortProtocol.UDP), 'UDP'],
]

/** Who a rule can be about. The one that keeps somebody out is mostly about an address. */
function sourcesOf(block: boolean, home: string): Option<string>[] {
  const everyone = { value: String(FirewallSource.EVERYONE), title: 'Everyone', text: block ? 'Also at home.' : 'Also from the internet, if your router forwards the port.' }
  const atHome = { value: String(FirewallSource.HOME), title: 'Devices at home', text: <Literals small>{`${home ? `\`${home}\`` : 'Your own network'}, and your devices over the VPN.`}</Literals> }
  const one = { value: String(FirewallSource.ADDRESS), title: 'One address', text: 'A single device, or a network.' }
  const containers = { value: String(FirewallSource.CONTAINERS), title: 'Containers of this node', text: 'For an app that uses a program of the node.' }
  return block ? [one, atHome, everyone] : [everyone, atHome, one, containers]
}

function RuleForm({ id, suggested }: { id?: string; suggested: Partial<FirewallRule> & Pick<FirewallRule, 'source'> }) {
  const { endTime } = suggested
  const home = useNetwork().data?.homeNetwork ?? ''
  const { draft, change, savedBy, failed } = useDraft('rule', {
    title: suggested.title ?? '',
    ports: suggested.ports ?? '',
    protocol: suggested.protocol ?? PortProtocol.UNSPECIFIED,
    source: suggested.source,
    address: suggested.address ?? '',
    block: suggested.block ?? false,
    limited: suggested.limited ?? false,
    lifetime: endTime ? ends : suggested.block && !id ? '24' : stays,
  })
  const { title, ports, protocol, source, address, block, limited, lifetime } = draft
  const form = useForm({ to: '/network/firewall' }, { savedBy, failed }, id ? 'Save' : block ? 'Block' : 'Add rule')
  const single = source === FirewallSource.ADDRESS
  // A rule that keeps an address out has the name of that address, unless somebody has given it another one.
  const isNamed = id !== undefined && title !== titleOfBlock(suggested.address ?? '')
  const name = !block || isNamed ? title : titleOfBlock(single ? address.trim() : source === FirewallSource.HOME ? 'devices at home' : 'everyone')
  const needsPorts = !single
  return (
    <PanelForm
      title={id ? `Change ${suggested.title}` : 'Add rule'}
      form={form}
      onSubmit={() => {
        const rule = { id, title: name, ports, protocol, source, address: single ? address : '', block, limited: limited && !block, endTime: endOf(lifetime, endTime) }
        form.propose.mutate({ case: 'saveFirewallRule', value: { rule } })
      }}
    >
      <Choice
        label="What it does"
        titled
        value={block ? 'block' : 'allow'}
        onChange={(value) => {
          const isBlock = value === 'block'
          if (isBlock !== block) change({ block: isBlock, ...(!id && { lifetime: isBlock ? '24' : stays, source: isBlock ? FirewallSource.ADDRESS : suggested.source }), ...(isBlock && source === FirewallSource.CONTAINERS && { source: FirewallSource.ADDRESS }) })
        }}
        options={[
          { value: 'allow', title: 'Allow', text: 'Lets connections in.' },
          { value: 'block', title: 'Block', text: 'Keeps somebody out, whatever else is allowed.' },
        ]}
      />
      {(!block || isNamed) && <TextField title="Name" value={title} onChange={(title) => change({ title })} placeholder="Printer" required />}
      {block && <Who {...{ block, home, source, address }} onChange={change} />}
      <div className="grid grid-cols-[1fr_120px] items-start gap-x-3">
        <TextField
          title="Ports"
          value={ports}
          onChange={(ports) => change({ ports })}
          placeholder={needsPorts ? '8080, 9000-9010' : 'All'}
          required={needsPorts}
          hint={needsPorts ? 'Several with commas, a range with a hyphen.' : 'Empty for all ports. Several with commas, a range with a hyphen.'}
        />
        <SelectField title="Protocol" value={String(protocol)} onChange={(value) => change({ protocol: Number(value) as PortProtocol })} options={protocols} />
      </div>
      {!block && <Who {...{ block, home, source, address }} onChange={change} />}
      <SelectField title="Ends" value={lifetime} onChange={(lifetime) => change({ lifetime })} options={endTime ? [[ends, when(endTime)], ...lifetimes] : lifetimes} />
      {!block && (
        <Toggle title="Slow down who tries it again and again" text="An address that connects many times in a short while has to wait. This helps against guessed passwords." checked={limited} onChange={(limited) => change({ limited })} />
      )}
    </PanelForm>
  )
}

interface WhoProps {
  block: boolean
  /** The network at home. */
  home: string
  source: FirewallSource
  address: string
  onChange: (part: { source?: FirewallSource; address?: string }) => void
}

function Who({ block, home, source, address, onChange }: WhoProps) {
  return (
    <>
      <Choice label="Who" titled value={String(source)} onChange={(value) => onChange({ source: Number(value) as FirewallSource })} options={sourcesOf(block, home)} />
      {source === FirewallSource.ADDRESS && <TextField title="Address" value={address} onChange={(address) => onChange({ address })} placeholder="192.168.1.40 or 10.8.0.0/24" required />}
    </>
  )
}

function endOf(lifetime: string, before?: Timestamp): Timestamp | undefined {
  if (lifetime === stays) return undefined
  if (lifetime === ends) return before
  return timestampFromDate(new Date(Date.now() + Number(lifetime) * 3_600_000))
}
