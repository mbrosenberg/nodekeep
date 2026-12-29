import { Access, type Route } from '../gen/nodekeep/v1/route_pb'

const accesses = {
  [Access.GROUPS]: 'Members of a group',
  [Access.EVERYONE]: 'Everyone who has an account',
  [Access.PUBLIC]: 'Everyone, without a sign-in',
}

export const accessOptions = Object.entries(accesses)

/** Who can open an address, in words. */
export const accessOf = (route: Route): string =>
  route.access === Access.GROUPS || route.access === Access.UNSPECIFIED ? route.groups.join(', ') : accesses[route.access]

export const addressOf = (host: string) => `https://${host}`
