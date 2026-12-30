import { Link, useParams } from '@tanstack/react-router'
import type { FormEvent } from 'react'
import type { Group, ListPeopleResponse, Person } from '../gen/nodekeep/v1/people_pb'
import { Actions, Button, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, TextField, Toggle } from '../ui/form'
import { dayOf } from '../ui/format'
import { Columns, Load, Note, Page, Section, Status, Table } from '../ui/parts'
import { useForm, usePropose } from '../ui/propose'
import { GroupChoice } from './group-choice'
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
  if (person.blocked) return <Status tone="critical">blocked</Status>
  return person.passkeys.length > 0 ? <Status tone="good">active</Status> : <Status tone="medium">no passkey yet</Status>
}

function PasskeyLink({ person }: { person: Person }) {
  if (person.blocked) return null
  return <ChangeButton word="Make passkey link" subject={`for ${person.name}`} change={{ case: 'makePasskeyLink', value: { person: person.id } }} />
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
              <Link to="/people/$id" params={{ id: person.id }} className="link">
                {person.name}
              </Link>
              <span className="text-muted block break-all">{person.email || person.username}</span>
            </>
          ),
        },
        { title: 'Groups', cell: (person) => titlesOf(person.groups, groups) || <span className="text-muted">none</span> },
        { title: 'Passkeys', wide: true, cell: (person) => person.passkeys.length },
        { title: 'State', cell: (person) => <StateOf person={person} /> },
        {
          title: '',
          cell: (person) => (
            <Actions>
              {person.passkeys.length === 0 && <PasskeyLink person={person} />}
              <ButtonLink word="Change" aria-label={`Change ${person.name}`} to="/people/$id" params={{ id: person.id }} />
            </Actions>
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
          { title: 'Members', cell: (group) => people.filter((person) => person.groups.includes(group.name)).map((person) => person.name).join(', ') || <span className="text-muted">nobody</span> },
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
  const person = people.data?.people.find((person) => person.id === id)
  return (
    <Page title={person?.name ?? 'Person'} path={path} status={person && <StateOf person={person} />}>
      <Load from={people}>
        {({ groups }) =>
          person ? (
            <Columns side={<Access person={person} />}>
              <PersonForm key={JSON.stringify([person.name, person.email, person.groups, person.blocked])} person={person} groups={groups} />
            </Columns>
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
      <Section title="Person">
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
      <div className="flex gap-3">
        <Button word="Cancel" onClick={cancel} />
        <Button word="Save" submit disabled={propose.isPending} />
      </div>
    </form>
  )
}

/** How a person signs in. */
function Access({ person }: { person: Person }) {
  return (
    <>
      <Section title="Passkeys" note={`User name ${person.username}`}>
        <Table
          label="Passkeys"
          rows={person.passkeys}
          rowKey={(passkey) => passkey.id}
          empty="There is none yet. Make a link, and let them open it on their own device."
          columns={[
            { title: 'Passkey', cell: (passkey) => passkey.name },
            { title: 'Added', cell: (passkey) => passkey.createTime && dayOf(passkey.createTime) },
            {
              title: '',
              cell: (passkey) => (
                <Actions>
                  <ChangeButton compact word="Remove" subject={`the passkey ${passkey.name}`} change={{ case: 'removePasskey', value: { personId: person.id, passkeyId: passkey.id } }} />
                </Actions>
              ),
            },
          ]}
        />
      </Section>
      <div className="flex flex-wrap gap-3">
        <PasskeyLink person={person} />
        <ChangeButton word="Sign out" subject={person.name} change={{ case: 'signOutPerson', value: { id: person.id } }} />
        <ChangeButton word="Remove" subject={person.name} change={{ case: 'removePerson', value: { id: person.id } }} then={{ leave: { to: '/people' } }} />
      </div>
    </>
  )
}
