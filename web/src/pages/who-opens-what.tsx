import type { ListPeopleResponse } from '../gen/nodekeep/v1/people_pb'
import type { Address } from '../gen/nodekeep/v1/network_pb'
import { count, listOf } from '../ui/format'
import { Section } from '../ui/parts'
import type { Step } from '../ui/path-layout'
import { PathPicture } from '../ui/path-picture'
import { Access } from '../gen/nodekeep/v1/route_pb'
import { groupsFor, presentIn } from './members'
import { isAdded } from './routes'
import { useNetwork } from './use-network'

/** What is open without a group, in a sentence for those with an account and one for everyone. */
function withoutGroup(addresses: Address[]) {
  const open = (access: Access) => addresses.filter(({ route }) => isAdded(route) && route?.access === access).map(({ title }) => title)
  return [
    { titles: open(Access.EVERYONE), to: 'everyone with an account' },
    { titles: open(Access.PUBLIC), to: 'everyone, without a sign-in' },
  ]
    .filter(({ titles }) => titles.length > 0)
    .map(({ titles, to }) => (titles.length === 1 ? `${titles[0]} needs no group. It is open to ${to}.` : `${listOf(titles)} need no group. They are open to ${to}.`))
    .join(' ')
}

/** Which person opens what, and through which group. */
export function WhoOpensWhat({ data: { people: everyone, groups } }: { data: ListPeopleResponse }) {
  const addresses = useNetwork().data?.addresses
  if (!addresses) return null
  const people = presentIn(everyone)
  const into = people.flatMap((person) => groupsFor(person).map((group): Step => [person.id, group]))
  const own = window.location.hostname
  const admins = groups.find(({ admins }) => admins)
  const out = groups.flatMap(({ name, hosts }) => [...(name === admins?.name ? [own] : []), ...hosts].map((host): Step => [name, host]))
  const hosts = [...new Set(out.map(([, host]) => host))]
  const titleOf = (host: string) => (host === own ? 'Nodekeep' : (addresses.find(({ route }) => route?.host === host)?.title ?? host))
  const openersIn = (group: string) => people.filter((person) => groupsFor(person).includes(group)).length
  const toAll = hosts.filter((host) => people.length > 1 && people.every((person) => out.some(([group, other]) => other === host && groupsFor(person).includes(group)))).map(titleOf)
  return (
    <Section title="Who opens what" note="A person opens what the groups of the person open">
      <PathPicture
        label="Who opens what"
        columns={[
          { title: 'Person', stops: people.map(({ id, name, passkeys, blocked }) => ({ key: id, title: name, text: blocked ? 'Blocked' : passkeys.length > 0 ? count(passkeys.length, 'passkey') : 'No passkey yet' })) },
          { title: 'Group', stops: groups.map(({ name, title, admins }) => ({ key: name, title, text: admins ? 'Can change everything' : count(openersIn(name), 'person', 'people') })) },
          { title: 'Opens', stops: hosts.map((host) => ({ key: host, title: titleOf(host), text: host, mono: true })) },
        ]}
        into={into}
        out={out}
        facts={[
          admins && (
            <>
              <strong className="text-bone-1 font-semibold">{openersIn(admins.name)}</strong> of {count(people.length, 'person', 'people')} can change everything
            </>
          ),
          toAll.length > 0 && (
            <>
              <strong className="text-bone-1 font-semibold">{listOf(toAll)}</strong> {toAll.length === 1 ? 'is' : 'are'} open to {people.length === 2 ? 'both' : `all ${people.length}`}
            </>
          ),
        ]}
        note={withoutGroup(addresses)}
      />
    </Section>
  )
}
