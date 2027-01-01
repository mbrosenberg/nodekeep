import type { Person } from '../gen/nodekeep/v1/people_pb'

/** The people who have an account. One who was removed is only kept for a while. */
export const presentIn = (people: Person[]) => people.filter(({ keptUntil }) => !keptUntil)

export const membersOf = (people: Person[], group: string) => presentIn(people).filter(({ groups }) => groups.includes(group))

/** The groups that open something for a person. One who is blocked cannot sign in, and so opens nothing. */
export const groupsFor = ({ blocked, groups }: Person) => (blocked ? [] : groups)
