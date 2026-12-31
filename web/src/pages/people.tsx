import { Link, useParams } from '@tanstack/react-router'
import type { FormEvent } from 'react'
import type { Group, ListPeopleResponse, Person } from '../gen/nodekeep/v1/people_pb'
import { nearDay } from '../ui/format'
import { Actions, Button, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, SaveOrCancel, TextField, Toggle } from '../ui/form'
import { Load, Note, Page, Section, Status, Table } from '../ui/parts'
import { useForm, usePropose } from '../ui/propose'
import { GroupChoice } from './group-choice'
import { PasskeyLink, PersonAccess } from './person-access'
import { titlesOf } from './routes'
import { usePeople } from './use-people'

const path = [{ title: 'People', link: { to: '/people' } as const }]

export function PeoplePage() {
  return (
    <Page title="People" text="One sign-in for all apps, with a passkey." actions={<ButtonLink word="Add person" to="/add-person" />}>
      <Load from={usePeople()}>
        {(data) => (
          <>
            <Persons data={data} />
            <Groups data={data} />
          </>
        )}
      </Load>
    </Page>
  )
}

function StateOf({ person }: { person: Person }) {
  if (person.keptUntil) return <span className="text-muted">Removed. Kept until {nearDay(person.keptUntil)}</span>
  if (person.blocked) return <Status tone="critical">blocked</Status>
  return person.passkeys.length > 0 ? <Status tone="good">active</Status> : <Status tone="medium">no passkey yet</Status>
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
                <span className="text-muted">{person.name}</span>
              ) : (
                <Link to="/people/$id" params={{ id: person.id }} className="link">
                  {person.name}
                </Link>
              )}
              <span className="text-muted block break-all">{person.email || person.username}</span>
            </>
          ),
        },
        { title: 'Groups', cell: (person) => <span className={person.keptUntil || person.groups.length === 0 ? 'text-muted' : ''}>{titlesOf(person.groups, groups) || 'none'}</span> },
        { title: 'Passkeys', wide: true, cell: (person) => !person.keptUntil && person.passkeys.length },
        { title: 'State', cell: (person) => (person.devices.some(({ unknown }) => unknown) ? <Status tone="high">new device</Status> : <StateOf person={person} />) },
        {
          title: '',
          cell: (person) =>
            person.keptUntil ? (
              <Actions><ChangeButton compact word="Undo" subject={person.name} change={{ case: 'restoreKept', value: { id: person.keptId } }} /></Actions>
            ) : (
              person.passkeys.length === 0 && <Actions><PasskeyLink person={person} /></Actions>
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
  const { draft: { title }, change, savedBy } = useDraft('group', { title: '' })
  const propose = usePropose(undefined, savedBy)
  const add = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'addGroup', value: { title } })
  }
  return (
    <Section title="Groups" note="An address says which groups can open it">
      <Table
        label="Groups"
        rows={groups}
        rowKey={(group) => group.name}
        empty="There is none."
        columns={[
          { title: 'Group', cell: (group) => group.title },
          { title: 'Members', cell: (group) => people.filter((person) => !person.keptUntil && person.groups.includes(group.name)).map((person) => person.name).join(', ') || <span className="text-muted">nobody</span> },
          { title: 'What it allows', wide: true, cell: (group) => <span className="break-words">{opens(group)}</span> },
          { title: '', cell: (group) => !group.admins && <Actions><ChangeButton compact word="Remove" subject={group.title} change={{ case: 'removeGroup', value: { name: group.name } }} /></Actions> },
        ]}
      />
      <form aria-label="Add group" onSubmit={add} className="flex flex-wrap items-end gap-3">
        <div className="w-full max-w-xs">
          <TextField title="Name of a new group" value={title} onChange={(title) => change({ title })} placeholder="Friends" required />
        </div>
        <Button word="Add group" submit disabled={propose.isPending} />
      </form>
    </Section>
  )
}

export function AddPersonPage() {
  return (
    <Page title="Add person" path={path}>
      <Load from={usePeople()}>{({ groups }) => <PersonForm groups={groups} />}</Load>
    </Page>
  )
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
  const { draft, change, savedBy } = useDraft('person', { name: person?.name ?? '', email: person?.email ?? '', username: '', groups: person?.groups ?? [], blocked: person?.blocked ?? false })
  const { propose, cancel } = useForm({ to: '/people' }, savedBy)
  // Somebody may have removed a group.
  const chosen = draft.groups.filter((name) => groups.some((group) => group.name === name))
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'savePerson', value: { person: { id: person?.id, ...draft, groups: chosen } } })
  }
  return (
    <form onSubmit={save} className="flex flex-col gap-6">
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
        <div className="card">
          <Toggle title="Blocked" text="Cannot sign in, and is signed out everywhere." checked={draft.blocked} onChange={(blocked) => change({ blocked })} />
        </div>
      )}
      <SaveOrCancel cancel={cancel} pending={propose.isPending} />
    </form>
  )
}
