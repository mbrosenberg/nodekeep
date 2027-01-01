import { durationMs } from '@bufbuild/protobuf/wkt'
import { useMutation } from '@tanstack/react-query'
import { Outlet, useSearch } from '@tanstack/react-router'
import { useState } from 'react'
import { api, messageOf } from '../api'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Answer, GetNetworkResponse, Name } from '../gen/nodekeep/v1/network_pb'
import type { Settings } from '../gen/nodekeep/v1/settings_pb'
import { Actions, Button, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, SelectField, TextField } from '../ui/form'
import { PanelForm } from '../ui/panel-form'
import { Columns, Facts, Item, Load, LongName, Note, Section } from '../ui/parts'
import { Table } from '../ui/table'
import { useForm } from '../ui/propose'
import { NetworkFrame } from './network'
import { useNetwork } from './use-network'

export function DnsPage() {
  const network = useNetwork()
  return (
    <NetworkFrame tab="Names" text="Names for your apps and devices at home." actions={<ButtonLink word="Add name" to="/network/names/name" resetScroll={false} />}>
      <Load from={network}>
        {(data) =>
          data.settings && (
            <>
              <Names network={data} settings={data.settings} />
              <Columns side={<Test />}>
                <Others network={data} settings={data.settings} />
              </Columns>
            </>
          )
        }
      </Load>
      <Outlet />
    </NetworkFrame>
  )
}

function Names({ network, settings }: { network: GetNetworkResponse; settings: Settings }) {
  return (
    <Section title="Names at home" note={`Your router has to give out ${settings.address} as DNS server`}>
      <Table
        label="Names at home"
        rows={network.names}
        rowKey={({ name }) => name}
        empty="There is none."
        columns={[
          { title: 'Name', cell: ({ name }) => <LongName>{name}</LongName> },
          { title: 'Leads to', cell: ({ address }) => <LongName>{address}</LongName> },
          { title: 'From', rank: 3, cell: ({ own }) => (own ? 'Nodekeep, for its addresses' : 'You') },
          {
            title: '',
            cell: ({ name, own }) =>
              !own && (
                <Actions about={{ kind: SubjectKind.NAME, name }} of={name} more={<ChangeButton word="Remove" subject={name} change={{ case: 'removeName', value: { name } }} />}>
                  <ButtonLink word="Change" label={`Change ${name}`} to="/network/names/name" search={{ old: name }} resetScroll={false} />
                </Actions>
              ),
          },
        ]}
      />
    </Section>
  )
}

/** Adds a name at home, or changes one. */
export function NamePanel() {
  const { old } = useSearch({ from: '/network/names/name' })
  const network = useNetwork().data
  if (!network?.settings) return null
  const entry = network.names.find(({ name, own }) => name === old && !own)
  return <NameForm key={old} entry={entry} domain={network.settings.domain} />
}

/** entry is the one to change, or nothing to add one. */
function NameForm({ entry, domain }: { entry?: Name; domain: string }) {
  const { draft, change, savedBy, failed } = useDraft('name', { name: entry?.name ?? '', address: entry?.address ?? '' })
  const form = useForm({ to: '/network/names' }, { savedBy, failed }, entry ? 'Save' : 'Add name')
  return (
    <PanelForm title={entry ? `Change ${entry.name}` : 'Add name'} form={form} onSubmit={() => form.propose.mutate({ case: 'setName', value: { oldName: entry?.name, name: draft } })}>
      <TextField title="Name" value={draft.name} onChange={(name) => change({ name })} placeholder="camera" required hint={`A single word is a name below ${domain}`} />
      <TextField title="Address of the device" value={draft.address} onChange={(address) => change({ address })} placeholder="192.168.1.40" required />
    </PanelForm>
  )
}

/** Who knows all other names. */
function Others({ network: { resolvers }, settings: { resolver } }: { network: GetNetworkResponse; settings: Settings }) {
  const known = resolvers.find(({ id }) => id === resolver)
  return (
    <Section title="Other names" note="CoreDNS asks this resolver">
      <Item title={known ? `${known.title}, encrypted` : resolver} action={<ButtonLink word="Change" label="Change the resolver" to="/network/names/resolver" resetScroll={false} />}>
        {!known && 'Without encryption'}
      </Item>
    </Section>
  )
}

const other = 'other'

export function ResolverPanel() {
  const network = useNetwork().data
  return network?.settings && <ResolverForm network={network} settings={network.settings} />
}

function ResolverForm({ network, settings }: { network: GetNetworkResponse; settings: Settings }) {
  const known = network.resolvers.some(({ id }) => id === settings.resolver)
  const { draft, change, savedBy, failed } = useDraft('resolver', { choice: known ? settings.resolver : other, address: known ? '' : settings.resolver })
  const { choice, address } = draft
  const form = useForm({ to: '/network/names' }, { savedBy, failed })
  const resolver = choice === other ? address : choice
  return (
    <PanelForm title="Change the resolver" form={form} disabled={resolver === settings.resolver} onSubmit={() => form.propose.mutate({ case: 'changeSettings', value: { settings: { ...settings, resolver } } })}>
      <SelectField title="DNS resolver" value={choice} onChange={(choice) => change({ choice })} options={[...network.resolvers.map(({ id, title }): [string, string] => [id, `${title}, encrypted`]), [other, 'Another one']]} />
      {choice === other && <TextField title="Address of the resolver" value={address} onChange={(address) => change({ address })} placeholder="192.168.1.1" required hint="Without encryption" />}
    </PanelForm>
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
