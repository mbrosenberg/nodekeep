import { useParams } from '@tanstack/react-router'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Group, ListPeopleResponse, Person } from '../gen/nodekeep/v1/people_pb'
import { clock, dayInText, isToday, nearDay, onDay } from '../ui/format'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Fields, SaveOrCancel, TextField, Toggle } from '../ui/form'
import { PanelForm } from '../ui/panel-form'
import { Load, Note, Page, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { NameLink } from '../ui/table-parts'
import { useForm } from '../ui/propose'
import { GroupChoice } from './group-choice'
import { PeopleFrame } from './people-frame'
import { AcceptDevice, PasskeyLink, PersonAccess, SignOutEverywhere } from './person-access'
import { nameOfDevice } from './devices'
import { titlesOf } from './routes'
import { usePeople } from './use-people'
import { WhoOpensWhat } from './who-opens-what'

const path = [{ title: 'People', link: { to: '/people' } as const }]

export function PeoplePage() {
  return (
    <PeopleFrame tab="People" actions={<ButtonLink word="Add person" to="/people/add" resetScroll={false} />}>
      {(data) => (
        <>
          <Persons data={data} />
          <WhoOpensWhat data={data} />
        </>
      )}
    </PeopleFrame>
  )
}

function StateOf({ person }: { person: Person }) {
  if (person.blocked) return <Status mark="off">blocked</Status>
  return person.passkeys.length > 0 ? <Status mark="good">active</Status> : <Status mark="look">no passkey yet</Status>
}

/** The device that a person uses now, or when that was the last time. */
function SignedIn({ person: { devices, signInTime } }: { person: Person }) {
  const all = devices.filter(({ signedIn }) => signedIn)
  const device = all.find(({ own }) => own) ?? all[0]
  if (!device) {
    return (
      <>
        Not now
        {signInTime && <span className="second-line">last {onDay(signInTime)}</span>}
      </>
    )
  }
  const more = all.length > 1 && ` and ${all.length - 1} more`
  return (
    <>
      {device.own ? 'This device' : nameOfDevice(device)}
      {more}
      <span className="second-line">
        {device.sinceTime && `since ${isToday(device.sinceTime) ? clock(device.sinceTime) : dayInText(device.sinceTime)}`}
        {!device.own && device.address && (
          <>
            {device.sinceTime && ', '}from <span className="type-mono-small">{device.address}</span>
          </>
        )}
      </span>
    </>
  )
}

function PersonActions({ person }: { person: Person }) {
  const about = { kind: SubjectKind.PERSON, name: person.id }
  if (person.keptUntil) {
    return (
      <Actions about={about}>
        <ChangeButton word="Undo" subject={person.name} change={{ case: 'restoreKept', value: { id: person.keptId } }} />
      </Actions>
    )
  }
  const unknown = person.devices.find(({ unknown }) => unknown)
  const first = unknown ? <AcceptDevice person={person} device={unknown} /> : person.passkeys.length === 0 && <PasskeyLink person={person} />
  return (
    <Actions
      about={about}
      of={person.name}
      more={
        <>
          {(unknown || person.passkeys.length > 0) && <PasskeyLink person={person} />}
          <SignOutEverywhere person={person} />
          <ChangeButton word="Remove" subject={person.name} change={{ case: 'removePerson', value: { id: person.id } }} />
        </>
      }
    >
      {first}
    </Actions>
  )
}

function Persons({ data: { people, groups } }: { data: ListPeopleResponse }) {
  return (
    <Table
      label="People"
      rows={people}
      rowKey={({ id }) => id}
      empty="There is nobody."
      columns={[
        {
          title: 'Person',
          width: 280,
          cell: ({ id, name, email, username, keptUntil }) => (
            <>
              {keptUntil ? (
                <span className="type-name text-bone-3">{name}</span>
              ) : (
                <NameLink to="/people/$id" params={{ id }}>
                  {name}
                </NameLink>
              )}
              <span className="type-mono text-bone-3 mt-px block break-all">{email || username}</span>
            </>
          ),
        },
        { title: 'Groups', stack: 'line', width: 220, cell: (person) => <span className={person.keptUntil || person.groups.length === 0 ? 'text-bone-3' : 'text-bone-2'}>{titlesOf(person.groups, groups) || 'None'}</span> },
        { title: 'Passkeys', rank: 3, align: 'right', width: 80, cell: (person) => !person.keptUntil && <span className="text-bone-2">{person.passkeys.length}</span> },
        { title: 'Signed in', rank: 2, width: 220, cell: (person) => !person.keptUntil && <span className="text-bone-2"><SignedIn person={person} /></span> },
        {
          title: 'State',
          stack: 'side',
          width: 180,
          cell: (person) =>
            person.keptUntil ? (
              <span className="text-bone-3">
                Removed<span className="second-line">Kept until {nearDay(person.keptUntil)}</span>
              </span>
            ) : person.devices.some(({ unknown }) => unknown) ? (
              <>
                <Status mark="look">new device</Status>
                <span className="second-line @min-[640px]:pl-4">Nodekeep has not seen it before</span>
              </>
            ) : (
              <StateOf person={person} />
            ),
        },
        { title: '', width: 140, cell: (person) => <PersonActions person={person} /> },
      ]}
    />
  )
}

/** What the members of a group can do. */
const opens = ({ admins, hosts }: Group) => {
  if (hosts.length > 0) return (admins ? 'Can change everything on this node. ' : '') + `Opens ${hosts.join(', ')}`
  return admins ? 'Can change everything on this node.' : 'Opens nothing yet. Choose it at an address.'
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
