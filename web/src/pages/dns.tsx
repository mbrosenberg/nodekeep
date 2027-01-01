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
import { SelectField, TextField } from '../ui/form'
import { PanelForm } from '../ui/panel-form'
import { Literals } from '../ui/literals'
import { Facts, Item, Load, LongName, Note, Section } from '../ui/parts'
import { Table } from '../ui/table'
import { useForm } from '../ui/propose'
import { FormLink, NetworkFrame } from './network'
import { useNetwork } from './use-network'

export function DnsPage() {
  const network = useNetwork()
  return (
    <NetworkFrame tab="Names" text={network.data?.settings && <Literals>{`Your router has to give out \`${network.data.settings.address}\` as DNS server.`}</Literals>} actions={<FormLink word="Add name" to="/network/names/name" />}>
      <Load from={network}>
        {(data) =>
          data.settings && (
            <>
              <Names names={data.names} />
              <Others network={data} settings={data.settings} />
              <Test />
            </>
          )
        }
      </Load>
      <Outlet />
    </NetworkFrame>
  )
}

function Names({ names }: { names: Name[] }) {
  return (
    <Table<Name>
      label="Names at home"
      compact
      rows={names}
      rowKey={({ name }) => name}
      empty="There is none."
      columns={[
        { title: 'Name', width: 360, cell: ({ name }) => <LongName>{name}</LongName> },
        { title: 'Leads to', width: 220, cell: ({ address }) => <LongName className="text-bone-2">{address}</LongName> },
        { title: 'From', width: 220, cell: ({ own }) => <span className="text-bone-3">{own ? 'Nodekeep, for its addresses' : 'You'}</span> },
        {
          title: '',
          width: 140,
          cell: ({ name, own }) =>
            !own && (
              <Actions about={{ kind: SubjectKind.NAME, name }} of={name} more={<ChangeButton word="Remove" subject={name} change={{ case: 'removeName', value: { name } }} />}>
                <ButtonLink word="Change" label={`Change ${name}`} to="/network/names/name" search={{ old: name }} resetScroll={false} />
              </Actions>
            ),
        },
      ]}
    />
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
    <Section title="Other names" note="Who knows those on the internet">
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
        className="flex flex-wrap items-end gap-3 [&>div]:w-80 [&>div]:max-md:w-full"
        onSubmit={(event) => {
          event.preventDefault()
          test.mutate(name)
        }}
      >
        <TextField title="Name to test" value={name} onChange={setName} placeholder="photos" required />
        <Button word="Test" submit className="md:min-h-9" disabled={test.isPending} />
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
