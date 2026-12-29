import { Access, type Route } from '../gen/nodekeep/v1/route_pb'

/** Who can open an address, in words. */
export function accessOf(route: Route): string {
  switch (route.access) {
    case Access.EVERYONE:
      return 'Everyone who has an account'
    case Access.PUBLIC:
      return 'Everyone, without a sign-in'
    default:
      return route.groups.join(', ')
  }
}

export const addressOf = (host: string) => `https://${host}`
