import type { AppService } from '../gen/nodekeep/v1/app_pb'
import type { Group } from '../gen/nodekeep/v1/people_pb'
import { Access, type Route } from '../gen/nodekeep/v1/route_pb'

const accesses = {
  [Access.GROUPS]: 'Members of a group',
  [Access.EVERYONE]: 'Everyone who has an account',
  [Access.PUBLIC]: 'Everyone, without a sign-in',
}

export const accessOptions = Object.entries(accesses)

/** The titles of groups. Until the groups are loaded, it takes their names. */
export const titlesOf = (names: string[], groups: Group[] = []) => names.map((name) => groups.find((group) => group.name === name)?.title ?? name).join(', ')

/** Who can open an address, in words. */
export function accessOf(route: Route, groups?: Group[]): string {
  const who = route.access === Access.GROUPS || route.access === Access.UNSPECIFIED ? titlesOf(route.groups, groups) : accesses[route.access]
  return route.appSignsIn ? `${who}. The app asks for the sign-in` : who
}

/** An address while the user writes it. */
export interface RouteDraft {
  host: string
  container: string
  port: string
  https: boolean
  access: Access
  groups: string[]
  internet: boolean
  appSignsIn: boolean
}

export const draftOf = (route?: Route): RouteDraft => ({
  host: route?.host ?? '',
  container: route?.container ?? '',
  port: route?.port ? String(route.port) : '',
  https: route?.https ?? false,
  access: route?.access ?? Access.GROUPS,
  groups: route?.groups ?? [],
  internet: route?.internet ?? false,
  appSignsIn: route?.appSignsIn ?? false,
})

/** The draft with a container of the app. Until the user chooses, the first one that listens to something is the best guess. */
export function withContainer(draft: RouteDraft, services: AppService[], routes: Route[] = []): RouteDraft {
  const first = services.find((service) => service.ports.length > 0) ?? services[0]
  if (!first || services.some((service) => service.container === draft.container)) return draft
  const port = first.ports[0] ?? routes.find((other) => other.container === first.container)?.port
  return { ...draft, container: first.container, port: String(port ?? draft.port) }
}

export const routeOf = (draft: RouteDraft, app: string) => ({
  host: draft.host,
  app,
  container: draft.container,
  port: Number(draft.port),
  https: draft.https,
  access: draft.access,
  groups: draft.access === Access.GROUPS ? draft.groups : [],
  internet: draft.internet,
  appSignsIn: draft.appSignsIn && draft.access !== Access.PUBLIC,
})

export const addressOf = (host: string) => `https://${host}`
