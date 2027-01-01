import { Outlet } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import type { ListPeopleResponse } from '../gen/nodekeep/v1/people_pb'
import { count, listOf } from '../ui/format'
import { EntryPage, Load } from '../ui/parts'
import { usePeople } from './use-people'

/** Says how many people there are, and whether everyone can sign in. */
function summaryOf({ people, groups }: ListPeopleResponse) {
  const present = people.filter(({ keptUntil }) => !keptUntil)
  const without = present.filter(({ passkeys }) => passkeys.length === 0).map(({ name }) => name)
  const passkeys = without.length === 0 ? 'Everyone has a passkey' : `${without.length > 3 ? `${without.length} people` : listOf(without)} ${without.length === 1 ? 'has' : 'have'} no passkey yet`
  return `${count(present.length, 'person', 'people')} in ${count(groups.length, 'group')}. ${passkeys}. One sign-in for all apps.`
}

/** What the tabs of the page about people have in common. */
export function PeopleFrame({ tab, actions, children }: { tab: string; actions?: ReactNode; children: (data: ListPeopleResponse) => ReactNode }) {
  const people = usePeople()
  const { data } = people
  return (
    <EntryPage entry="people" tab={tab} text={data && summaryOf(data)} actions={actions} counts={{ People: data?.people.filter(({ keptUntil }) => !keptUntil).length, Groups: data?.groups.length }}>
      <Load from={people}>{children}</Load>
      <Outlet />
    </EntryPage>
  )
}
