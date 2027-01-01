import { Link, useSearch } from '@tanstack/react-router'
import { Fragment } from 'react'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Address } from '../gen/nodekeep/v1/network_pb'
import type { Group, ListPeopleResponse, Person } from '../gen/nodekeep/v1/people_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { ChoiceOfMany, TextField } from '../ui/form'
import { Section } from '../ui/parts'
import { PanelForm } from '../ui/panel-form'
import { useForm } from '../ui/propose'
import { Table } from '../ui/table'
import { membersOf, presentIn } from './members'
import { PeopleFrame } from './people-frame'
import { useNetwork } from './use-network'
import { usePeople } from './use-people'
import { WhoOpensWhat } from './who-opens-what'

/** An address by the name of what it leads to, with a link to that. */
function OpenedLink({ host, addresses = [] }: { host: string; addresses?: Address[] }) {
  const address = addresses.find(({ route }) => route?.host === host)
  if (address?.route?.app) {
    return (
      <Link to="/apps/$name" params={{ name: address.route.app }} className="target hover:underline">
        {address.title}
      </Link>
    )
  }
  return (
    <Link to="/network/address" search={{ host }} className="target hover:underline">
      {address?.title || host}
    </Link>
  )
}

function Opens({ group: { admins, hosts } }: { group: Group }) {
  const addresses = useNetwork().data?.addresses
  if (hosts.length === 0) return admins ? 'Can change everything on this node' : <span className="text-bone-3">Nothing yet</span>
  return (
    <>
      {admins && 'Can change everything on this node, and opens '}
      {hosts.map((host, index) => (
        <Fragment key={host}>
          {index > 0 && ', '}
          <OpenedLink host={host} addresses={addresses} />
        </Fragment>
      ))}
    </>
  )
}

function Groups({ data: { people, groups } }: { data: ListPeopleResponse }) {
  return (
    <div>
      <Table
        label="Groups"
        rows={groups}
        rowKey={({ name }) => name}
        empty="There is no group."
        columns={[
          { title: 'Group', width: 220, cell: ({ title }) => <span className="type-name">{title}</span> },
          { title: 'Members', stack: 'line', width: 280, cell: ({ name }) => <span className="text-bone-2">{membersOf(people, name).map((person) => person.name).join(', ') || <span className="text-bone-3">Nobody</span>}</span> },
          { title: 'Opens', stack: 'line', width: 420, cell: (group) => <span className="text-bone-2"><Opens group={group} /></span> },
          {
            title: '',
            width: 200,
            cell: ({ name, title, admins }) =>
              !admins && (
                <Actions about={{ kind: SubjectKind.GROUP, name }} of={title} more={<ChangeButton word="Remove" subject={title} change={{ case: 'removeGroup', value: { name } }} />}>
                  <ButtonLink word="Change" label={`Change ${title}`} to="/people/groups/change" search={{ group: name }} resetScroll={false} />
                </Actions>
              ),
          },
        ]}
      />
      <p className="type-small text-bone-3 pt-3">
        Which group opens an address is set at the address, in{' '}
        <Link to="/network/addresses" className="link">
          Network
        </Link>
        .
      </p>
    </div>
  )
}

export function GroupsPage() {
  return (
    <PeopleFrame tab="Groups" actions={<ButtonLink word="Add group" to="/people/groups/add" resetScroll={false} />}>
      {(data) => (
        <>
          <Groups data={data} />
          <WhoOpensWhat data={data} />
        </>
      )}
    </PeopleFrame>
  )
}

export function AddGroup() {
  const people = usePeople().data?.people
  return people && <GroupForm people={people} />
}

export function ChangeGroup() {
  const { group: name } = useSearch({ from: '/people/groups/change' })
  const data = usePeople().data
  const group = data?.groups.find((group) => group.name === name && !group.admins)
  const people = data?.people ?? []
  // Somebody else can change it in the meantime. The form then begins with that, and keeps what this user has typed.
  return group && <GroupForm key={JSON.stringify([name, group.title, membersOf(people, name).map(({ id }) => id)])} group={group} people={people} />
}

/** A new group, or one that is there. */
function GroupForm({ group, people }: { group?: Group; people: Person[] }) {
  const present = presentIn(people)
  const { draft, change, savedBy, failed } = useDraft(`group ${group?.name ?? ''}`, { title: group?.title ?? '', members: group ? membersOf(people, group.name).map(({ id }) => id) : [] })
  const form = useForm({ to: '/people/groups' }, { savedBy, failed }, group ? 'Save' : 'Add group')
  // Somebody may have removed a person.
  const members = draft.members.filter((id) => present.some((person) => person.id === id))
  const save = () => form.propose.mutate(group ? { case: 'saveGroup', value: { name: group.name, title: draft.title, members } } : { case: 'addGroup', value: { title: draft.title, members } })
  return (
    <PanelForm title={group ? `Change ${group.title}` : 'Add group'} form={form} onSubmit={save}>
      <TextField title="Name" value={draft.title} onChange={(title) => change({ title })} placeholder="Friends" required />
      <Section title="Members">
        <ChoiceOfMany title="Members" options={present.map(({ id, name, email, username }) => ({ value: id, title: name, text: email || username }))} chosen={members} onChange={(members) => change({ members })} />
      </Section>
    </PanelForm>
  )
}
