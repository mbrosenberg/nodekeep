import { durationMs } from '@bufbuild/protobuf/wkt'
import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { api, messageOf } from '../api'
import type { Answer, GetNetworkResponse, Name } from '../gen/nodekeep/v1/network_pb'
import type { Settings } from '../gen/nodekeep/v1/settings_pb'
import { Actions, Button, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, SelectField, TextField } from '../ui/form'
import { Columns, Facts, Load, Note, Page, Section, Table } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { MovedNote } from './routing'
import { useNetwork } from './use-network'

export function DnsPage() {
  const network = useNetwork()
  return (
    <Page title="DNS" text="Names for your apps and devices at home.">
      <Load from={network}>
        {(data) =>
          data.settings && (
            <>
              <MovedNote network={data} />
              <Names network={data} settings={data.settings} />
              <Columns side={<Test />}>
                <Resolver key={data.settings.resolver} network={data} settings={data.settings} />
              </Columns>
            </>
          )
        }
      </Load>
    </Page>
  )
}

function Names({ network, settings }: { network: GetNetworkResponse; settings: Settings }) {
  const { draft, change, savedBy } = useDraft('name', { old: '', name: '', address: '' })
  const changed = network.names.find(({ name, own }) => name === draft.old && !own)
  return (
    <Section title="Names at home" note={`Your router has to give out ${settings.address} as DNS server`}>
      <Table
        label="Names at home"
        rows={network.names}
        rowKey={({ name }) => name}
        empty="There is none."
        columns={[
          { title: 'Name', cell: ({ name }) => <span className="break-all">{name}</span> },
          { title: 'Leads to', cell: ({ address }) => address },
          { title: 'From', wide: true, cell: ({ own }) => (own ? 'Nodekeep, for its addresses' : 'You') },
          {
            title: '',
            cell: (entry) =>
              !entry.own && (
                <Actions>
                  <Button word="Change" label={`Change ${entry.name}`} pressed={changed === entry} onClick={() => change(changed === entry ? { old: '', name: '', address: '' } : { old: entry.name, name: entry.name, address: entry.address })} />
                  <ChangeButton compact word="Remove" subject={entry.name} change={{ case: 'removeName', value: { name: entry.name } }} />
                </Actions>
              ),
          },
        ]}
      />
      <NameForm entry={changed} domain={settings.domain} name={draft.name} address={draft.address} onChange={change} savedBy={savedBy} />
    </Section>
  )
}

interface NameFormProps {
  /** The one to change, or none to add one. */
  entry?: Name
  domain: string
  name: string
  address: string
  onChange: (fields: { name?: string; address?: string }) => void
  savedBy: (run: string) => void
}

function NameForm({ entry, domain, name, address, onChange, savedBy }: NameFormProps) {
  const propose = usePropose(undefined, savedBy)
  return (
    <form
      aria-label={entry ? `Change ${entry.name}` : 'Add name'}
      className="flex flex-col gap-3"
      onSubmit={(event) => {
        event.preventDefault()
        propose.mutate({ case: 'setName', value: { oldName: entry?.name, name: { name, address } } })
      }}
    >
      <Fields>
        <TextField title="Name" value={name} onChange={(name) => onChange({ name })} placeholder="camera" required hint={`A single word is a name below ${domain}`} />
        <TextField title="Address of the device" value={address} onChange={(address) => onChange({ address })} placeholder="192.168.1.40" required />
      </Fields>
      <Button word={entry ? 'Save' : 'Add name'} submit className="self-start" disabled={propose.isPending} />
    </form>
  )
}

const other = 'other'

/** Who knows all other names. */
function Resolver({ network, settings }: { network: GetNetworkResponse; settings: Settings }) {
  const known = network.resolvers.some(({ id }) => id === settings.resolver)
  const { draft, change, savedBy } = useDraft('resolver', { choice: known ? settings.resolver : other, address: known ? '' : settings.resolver })
  const { choice, address } = draft
  const propose = usePropose(undefined, savedBy)
  const resolver = choice === other ? address : choice
  return (
    <Section title="For all other names" note="CoreDNS asks this resolver">
      <form
        className="flex flex-col gap-3"
        onSubmit={(event) => {
          event.preventDefault()
          propose.mutate({ case: 'changeSettings', value: { settings: { ...settings, resolver } } })
        }}
      >
        <Fields>
          <SelectField title="DNS resolver" value={choice} onChange={(choice) => change({ choice })} options={[...network.resolvers.map(({ id, title }): [string, string] => [id, `${title}, encrypted`]), [other, 'Another one']]} />
          {choice === other && <TextField title="Address of the resolver" value={address} onChange={(address) => change({ address })} placeholder="192.168.1.1" required hint="Without encryption" />}
        </Fields>
        <Button word="Save" submit className="self-start" disabled={resolver === settings.resolver || propose.isPending} />
      </form>
    </Section>
  )
}

function Test() {
  const [name, setName] = useState('')
  const test = useMutation({ mutationFn: (name: string) => api.lookUpName({ name }) })
  return (
    <Section title="Test a name">
      <form
        className="flex flex-col gap-3"
        onSubmit={(event) => {
          event.preventDefault()
          test.mutate(name)
        }}
      >
        <Fields>
          <TextField title="Name to test" value={name} onChange={setName} placeholder="photos" required />
        </Fields>
        <Button word="Test" submit className="self-start" disabled={test.isPending} />
      </form>
      {test.error && <Note title="This cannot be tested">{messageOf(test.error)}</Note>}
      {test.data && (
        <div aria-live="polite">
          <Facts
            facts={[
              ['Name', test.data.name],
              ['At home', answerOf(test.data.home)],
              ['On the internet', answerOf(test.data.internet)],
            ]}
          />
        </div>
      )}
    </Section>
  )
}

function answerOf(answer?: Answer): string {
  if (!answer || answer.error) return answer?.error ?? ''
  const time = answer.time ? `, ${Math.max(1, Math.round(durationMs(answer.time)))} ms` : ''
  return (answer.addresses.join(', ') || 'Nobody knows it') + time
}
