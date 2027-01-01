import { Link, Outlet, useParams } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Group, ListPeopleResponse, Person } from '../gen/nodekeep/v1/people_pb'
import { nearDay } from '../ui/format'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, SaveOrCancel, TextField, Toggle } from '../ui/form'
import { PanelForm } from '../ui/panel-form'
import { EntryPage, Load, Note, Page, Section, Status, Table } from '../ui/parts'
import { useForm } from '../ui/propose'
import { GroupChoice } from './group-choice'
import { PasskeyLink, PersonAccess } from './person-access'
import { titlesOf } from './routes'
import { usePeople } from './use-people'

const path = [{ title: 'People', link: { to: '/people' } as const }]

function PeopleFrame({ tab, text, actions, children }: { tab: string; text: string; actions?: ReactNode; children: (data: ListPeopleResponse) => ReactNode }) {
  const people = usePeople()
  return (
    <EntryPage entry="people" tab={tab} text={text} actions={actions} counts={{ People: people.data?.people.filter(({ keptUntil }) => !keptUntil).length, Groups: people.data?.groups.length }}>
      <Load from={people}>{children}</Load>
      <Outlet />
    </EntryPage>
  )
}

export function PeoplePage() {
  return (
    <PeopleFrame tab="People" text="One sign-in for all apps, with a passkey." actions={<ButtonLink word="Add person" to="/people/add" resetScroll={false} />}>
      {(data) => <Persons data={data} />}
    </PeopleFrame>
  )
}

export function GroupsPage() {
  return (
    <PeopleFrame tab="Groups" text="Who may open what. Each address says which groups can open it." actions={<ButtonLink word="Add group" to="/people/groups/add" resetScroll={false} />}>
      {(data) => <Groups data={data} />}
    </PeopleFrame>
  )
}

function StateOf({ person }: { person: Person }) {
  if (person.keptUntil) return <span className="text-bone-3">Removed. Kept until {nearDay(person.keptUntil)}</span>
  if (person.blocked) return <Status mark="off">blocked</Status>
  return person.passkeys.length > 0 ? <Status mark="good">active</Status> : <Status mark="look">no passkey yet</Status>
}

function Persons({ data: { people, groups } }: { data: ListPeopleResponse }) {
  return (
    <Table
      label="People"
      rows={people}
      rowKey={(person) => person.id}
      empty="There is nobody."
      columns={[
        {
          title: 'Person',
          cell: (person) => (
            <>
              {person.keptUntil ? (
                <span className="text-bone-3">{person.name}</span>
              ) : (
                <Link to="/people/$id" params={{ id: person.id }} className="link">
                  {person.name}
                </Link>
              )}
              <span className="text-bone-3 block break-all">{person.email || person.username}</span>
            </>
          ),
        },
        { title: 'Groups', cell: (person) => <span className={person.keptUntil || person.groups.length === 0 ? 'text-bone-3' : ''}>{titlesOf(person.groups, groups) || 'none'}</span> },
        { title: 'Passkeys', wide: true, cell: (person) => !person.keptUntil && person.passkeys.length },
        { title: 'State', cell: (person) => (person.devices.some(({ unknown }) => unknown) ? <Status mark="look">new device</Status> : <StateOf person={person} />) },
        {
          title: '',
          cell: (person) =>
            person.keptUntil ? (
              <Actions about={{ kind: SubjectKind.PERSON, name: person.id }}><ChangeButton compact word="Undo" subject={person.name} change={{ case: 'restoreKept', value: { id: person.keptId } }} /></Actions>
            ) : (
              person.passkeys.length === 0 && <Actions about={{ kind: SubjectKind.PERSON, name: person.id }}><PasskeyLink person={person} /></Actions>
            ),
        },
      ]}
    />
  )
}

/** What the members of a group can do. */
const opens = ({ admins, hosts }: Group) => {
  if (hosts.length > 0) return (admins ? 'Can change everything on this node. ' : '') + `Opens ${hosts.join(', ')}`
  return admins ? 'Can change everything on this node.' : 'Opens nothing yet. Choose it at an address.'
}

function Groups({ data: { people, groups } }: { data: ListPeopleResponse }) {
  return (
    <Table
      label="Groups"
      rows={groups}
      rowKey={(group) => group.name}
      empty="There is none."
      columns={[
        { title: 'Group', cell: (group) => group.title },
        { title: 'Members', cell: (group) => people.filter((person) => !person.keptUntil && person.groups.includes(group.name)).map((person) => person.name).join(', ') || <span className="text-bone-3">nobody</span> },
        { title: 'What it allows', wide: true, cell: (group) => <span className="break-words">{opens(group)}</span> },
        { title: '', cell: (group) => !group.admins && <Actions about={{ kind: SubjectKind.GROUP, name: group.name }}><ChangeButton compact word="Remove" subject={group.title} change={{ case: 'removeGroup', value: { name: group.name } }} /></Actions> },
      ]}
    />
  )
}

export function AddGroup() {
  const { draft, change, savedBy, failed } = useDraft('group', { title: '' })
  const form = useForm({ to: '/people/groups' }, { savedBy, failed }, 'Add group')
  return (
    <PanelForm title="Add group" form={form} onSubmit={() => form.propose.mutate({ case: 'addGroup', value: { title: draft.title } })}>
      <TextField title="Name" value={draft.title} onChange={(title) => change({ title })} placeholder="Friends" required />
    </PanelForm>
  )
}

export function AddPerson() {
  const people = usePeople().data
  return people && <PersonForm groups={people.groups} />
}

export function PersonPage() {
  const { id } = useParams({ from: '/people/$id' })
  const people = usePeople()
  const person = people.data?.people.find((person) => person.id === id && !person.keptUntil)
  return (
    <Page
      title={person?.name ?? 'Person'}
      text={people.data?.groups.some(({ admins, name }) => admins && person?.groups.includes(name)) ? 'Administrator' : undefined}
      path={path}
      about={{ kind: SubjectKind.PERSON, name: id }}
      status={person && <StateOf person={person} />}
      actions={person && <ChangeButton word="Remove" subject={person.name} change={{ case: 'removePerson', value: { id: person.id } }} then={{ leave: { to: '/people' } }} />}
    >
      <Load from={people}>
        {({ groups }) =>
          person ? (
            <>
              <PersonAccess person={person} />
              <PersonForm key={JSON.stringify([person.name, person.email, person.groups, person.blocked])} person={person} groups={groups} />
            </>
          ) : (
            <Note title="There is no such person" action={<ButtonLink word="Back" to="/people" />} />
          )
        }
      </Load>
    </Page>
  )
}

function PersonForm({ person, groups }: { person?: Person; groups: Group[] }) {
  const { draft, change, savedBy, failed } = useDraft('person', { name: person?.name ?? '', email: person?.email ?? '', username: '', groups: person?.groups ?? [], blocked: person?.blocked ?? false })
  const form = useForm({ to: '/people' }, { savedBy, failed }, person ? 'Save' : 'Add person')
  // Somebody may have removed a group.
  const chosen = draft.groups.filter((name) => groups.some((group) => group.name === name))
  const save = () => form.propose.mutate({ case: 'savePerson', value: { person: { id: person?.id, ...draft, groups: chosen } } })
  const fields = (
    <>
      <Section title="Person" note={person && `User name ${person.username}`}>
        <Fields>
          <TextField title="Name" value={draft.name} onChange={(name) => change({ name })} required />
          <TextField title="Email address" value={draft.email} onChange={(email) => change({ email })} hint="Some apps recognize people by it" />
          {!person && <TextField title="User name" value={draft.username} onChange={(username) => change({ username })} hint="Leave it empty, and it is made from the name. It cannot change later." />}
        </Fields>
      </Section>
      <Section title="Groups">
        <GroupChoice groups={groups} chosen={chosen} onChange={(groups) => change({ groups })} text={opens} />
      </Section>
      {person && (
        <Toggle title="Blocked" text="Cannot sign in, and is signed out everywhere." checked={draft.blocked} onChange={(blocked) => change({ blocked })} />
      )}
    </>
  )
  if (!person) {
    return (
      <PanelForm title="Add person" form={form} onSubmit={save}>
        {fields}
      </PanelForm>
    )
  }
  return (
    <form
      onSubmit={(event) => {
        event.preventDefault()
        save()
      }}
      className="flex flex-col gap-10"
    >
      {fields}
      <SaveOrCancel cancel={form.cancel} pending={form.propose.isPending} />
    </form>
  )
}
