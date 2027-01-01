import { create, type MessageInitShape } from '@bufbuild/protobuf'
import type { AppService } from '../gen/nodekeep/v1/app_pb'
import type { Group } from '../gen/nodekeep/v1/people_pb'
import { listOf } from '../ui/format'
import { Access, type DeviceCertificate, HomeDeviceSchema, type Route, type RouteSchema } from '../gen/nodekeep/v1/route_pb'

/** What an address can lead to. */
export type Target = 'app' | 'device'

const accesses = {
  [Access.GROUPS]: 'Members of a group',
  [Access.EVERYONE]: 'Everyone who has an account',
  [Access.PUBLIC]: 'Everyone, without a sign-in',
}

export const accessOptions = Object.entries(accesses).map(([value, title]) => ({ value, title }))

/** Until the groups are loaded, it takes their names. */
const titles = (names: string[], groups: Group[] = []) => names.map((name) => groups.find((group) => group.name === name)?.title ?? name)

/** The titles of groups, one after the other. */
export const titlesOf = (names: string[], groups?: Group[]) => titles(names, groups).join(', ')

/** Who can open an address, in words. */
export function accessOf(route: Route, groups?: Group[]): string {
  const who = route.access === Access.GROUPS || route.access === Access.UNSPECIFIED ? titlesOf(route.groups, groups) : accesses[route.access]
  return route.appSignsIn ? `${who}. The app asks for the sign-in` : who
}

/** Who can open one of some addresses, in as few words as possible. */
export function openTo(routes: Route[], groups?: Group[]): string {
  if (routes.some(({ access }) => access === Access.PUBLIC)) return 'Everyone'
  if (routes.some(({ access }) => access === Access.EVERYONE)) return 'Everyone with an account'
  return listOf(titles([...new Set(routes.flatMap(({ groups }) => groups))], groups)) || 'Nobody yet'
}

/** Tells whether somebody has added the address. Nobody can change those of Nodekeep itself. */
export const isAdded = (route?: Route) => !!route?.app || !!route?.device

/** An address while the user writes it. */
export interface RouteDraft {
  host: string
  target: Target
  container: string
  /** What the page with the apps calls a device. */
  title: string
  /** The IP address of a device. */
  device: string
  port: string
  https: boolean
  access: Access
  groups: string[]
  internet: boolean
  appSignsIn: boolean
}

export const draftOf = (route?: Route): RouteDraft => ({
  host: route?.host ?? '',
  target: route?.device ? 'device' : 'app',
  title: route?.device?.title ?? '',
  device: route?.device?.address ?? '',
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

/** Tells whether both lead to the same place, where the same certificate is right. */
const samePlace = (draft: RouteDraft, route: Route) => draft.device.trim() === route.device?.address && Number(draft.port) === route.port && draft.https && route.https

/**
 * The address that the draft describes. before is the one of today. Nodekeep remembers the
 * certificate of a device, until the address leads to another one.
 */
export const routeOf = (draft: RouteDraft, app: string, before?: Route): MessageInitShape<typeof RouteSchema> => ({
  host: draft.host,
  ...(draft.target === 'device'
    ? { device: { title: draft.title.trim(), address: draft.device.trim(), ...(before?.device && samePlace(draft, before) && { certificate: before.device.certificate, public: before.device.public }) } }
    : { app, container: draft.container }),
  port: Number(draft.port),
  https: draft.https,
  access: draft.access,
  groups: draft.access === Access.GROUPS ? draft.groups : [],
  internet: draft.internet,
  appSignsIn: draft.target === 'app' && draft.appSignsIn && draft.access !== Access.PUBLIC,
})

/** Names what an address leads to, to tell it from another place. */
export const placeOf = ({ host, device, container, port, https }: MessageInitShape<typeof RouteSchema>) => JSON.stringify([host, device?.address, container || undefined, port, https])

/** The change that lets an address lead to its device again, which has another certificate now. */
export const acceptOf = (route: Route, { certificate, public: isPublic }: DeviceCertificate) =>
  ({ case: 'setRoute', value: { host: route.host, route: { ...route, device: create(HomeDeviceSchema, { title: route.device?.title, address: route.device?.address, certificate, public: isPublic }) } } }) as const

export const addressOf = (host: string) => `https://${host}`
