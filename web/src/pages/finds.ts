import type { LinkProps } from '@tanstack/react-router'
import type { Change } from '../api'
import type { ListJobsResponse, ListPlaybooksResponse } from '../gen/nodekeep/v1/automation_pb'
import type { GetBackupsResponse } from '../gen/nodekeep/v1/backup_pb'
import type { ListImagesResponse, ListVolumesResponse } from '../gen/nodekeep/v1/docker_pb'
import type { GetNetworkResponse } from '../gen/nodekeep/v1/network_pb'
import type { ListServicesResponse } from '../gen/nodekeep/v1/node_pb'
import type { ListPeopleResponse } from '../gen/nodekeep/v1/people_pb'
import type { ListSecretsResponse } from '../gen/nodekeep/v1/secret_pb'
import { type ListVulnerabilitiesResponse, type ScanTarget, TargetKind } from '../gen/nodekeep/v1/security_pb'
import type { ListWorkloadsResponse, Workload } from '../gen/nodekeep/v1/workload_pb'
import type { Word } from '../ui/words'
import { count } from '../ui/format'
import type { IconName } from '../ui/icons'
import { shortName } from './docker-names'
import { type Offer, powerOf, powerOfService, updatable } from './offers'
import { newest, targetsOf } from './patches'
import { keyOfSecret } from './secret-texts'
import { wordsOf } from './security-filter'
import { isAdded } from './routes'
import { nameOfPlaybook } from './automation-texts'
import { missingIn } from './variable-values'

interface Found {
  title: string
  /** What it is, or where in the menu. */
  kind: string
  /** Tells it apart from others with the same title. */
  detail?: string
}

/** Something to go to. */
export interface Place extends Found {
  link: LinkProps
  /** That of its entry in the menu, for a page. */
  icon?: IconName
  /** Tells that it is what something writes, and not its page. */
  log?: boolean
}

/** Something to do now, as the button for it would do it. */
interface Action extends Found {
  word: Word
  change: Change
}

export type Find = (Place | Action) & {
  /** Tells it apart from all others. */
  key: string
  /** What a text can find, in small letters. */
  words: string
}

/** What the node has said about itself. Parts of it may be missing. */
export interface Known {
  workloads?: ListWorkloadsResponse
  network?: GetNetworkResponse
  secrets?: ListSecretsResponse
  people?: ListPeopleResponse
  jobs?: ListJobsResponse
  playbooks?: ListPlaybooksResponse
  services?: ListServicesResponse
  volumes?: ListVolumesResponse
  images?: ListImagesResponse
  security?: ListVulnerabilitiesResponse
  backups?: GetBackupsResponse
}

const place = (found: Place, ...words: string[]): Find => ({ ...found, key: `${found.kind} ${found.title} ${JSON.stringify(found.link)}`, words: wordsOf(found.title, found.detail, ...words) })

/** An action has only what it is about in its words. A text finds its own word separately. */
const action = ({ word, change }: Offer, subject: string, kind: string, ...words: string[]): Find => ({
  title: `${word} ${subject}`,
  kind,
  word,
  change,
  key: `${word} ${subject} ${JSON.stringify(change.value)}`,
  words: wordsOf(subject, ...words),
})

const containerPlace = (name: string, detail?: string) => place({ title: name, kind: 'Container', detail, link: { to: '/containers/$name', params: { name } } })

/** An app or a service of the platform has a page. That of a service with one container is the one of the container. */
function workloadPlace({ name, title, containers }: Workload, app: boolean): Find {
  const [only, ...others] = containers
  const names = containers.map((container) => container.name)
  if (app) return place({ title, kind: 'App', link: { to: '/apps/$name', params: { name } } }, ...names)
  return place({ title, kind: 'Platform service', link: only && others.length === 0 ? { to: '/containers/$name', params: { name: only.name } } : { to: '/nodes/platform' } }, ...names)
}

function workloadActions(workload: Workload, kind: string, targets: ScanTarget[]): Find[] {
  const { name, title, containers, canStop, interruption } = workload
  const names = containers.map((container) => container.name)
  const own = targetsOf(targets, names)
  const ids = own.map((target) => target.id)
  const offers = powerOf({ workload: name, containers, canStop, gone: interruption?.incomplete })
  if (newest(own.flatMap(({ update }) => update ?? [])).length > 0) offers.push({ word: 'Update', change: { case: 'setAppVersion', value: { app: name } } })
  if (ids.length > 0) offers.push({ word: 'Scan', change: { case: 'scan', value: { targets: ids } } }, { word: 'Check', change: { case: 'scan', value: { targets: ids, versionsOnly: true } } })
  const single = containers.length > 1 ? containers : []
  return [
    ...offers.map((offer) => action(offer, title, kind, ...names)),
    ...single.flatMap((container) => powerOf({ workload: name, containers: [container], single: true, canStop }).map((offer) => action(offer, container.name, 'Container'))),
  ]
}

function backupsIn(backups?: GetBackupsResponse): Find[] {
  if (!backups?.target) return []
  const items = backups.items.filter((item) => item.present)
  return [
    ...items.map((item) => action({ word: 'Back up', change: { case: 'backUp', value: { items: [item.name] } } }, item.title, 'Backups')),
    action({ word: 'Back up', change: { case: 'backUp', value: {} } }, 'everything', 'Backups', 'all'),
  ]
}

function actionsIn({ workloads, services, jobs, playbooks, security, backups }: Known): Find[] {
  const { apps, platform, unmanaged } = workloads ?? { apps: [], platform: [], unmanaged: [] }
  const targets = security?.targets ?? []
  const updateAll = (workloads: Workload[], kind: string) => {
    const names = updatable(workloads, targets).map(({ name }) => name)
    return names.length < 2 ? [] : [action({ word: 'Update all', change: { case: 'updateWorkloads', value: { names } } }, 'with a newer version', kind)]
  }
  return [
    ...apps.flatMap((app) => workloadActions(app, 'App', targets)),
    ...platform.flatMap((service) => workloadActions(service, 'Platform service', targets)),
    ...unmanaged.flatMap((container) => {
      const offers = powerOf({ workload: '', containers: [container], single: true, canStop: true })
      const ids = targetsOf(targets, [container.name]).map((target) => target.id)
      if (ids.length > 0) offers.push({ word: 'Scan', change: { case: 'scan', value: { targets: ids } } })
      return offers.map((offer) => action(offer, container.name, 'Container'))
    }),
    ...updateAll(apps, 'Apps'),
    ...updateAll(platform, 'Platform'),
    ...backupsIn(backups),
    ...(jobs?.jobs ?? []).map((job) => action({ word: 'Run', change: { case: 'runJob', value: { name: job.name } } }, job.settings?.title || job.name, 'Job')),
    ...(playbooks?.playbooks ?? []).flatMap((playbook) => {
      const { name, check, variables } = playbook
      if (missingIn(variables, {})) return [] // Its page and its jobs have a form for the values.
      const offers: Offer[] = [{ word: 'Check', change: { case: 'checkPlaybook', value: { name } } }]
      if (check) offers.push({ word: 'Run', change: { case: 'runPlaybook', value: { name } } })
      return offers.map((offer) => action(offer, nameOfPlaybook(playbook), 'Playbook'))
    }),
    action({ word: 'Scan', change: { case: 'scan', value: {} } }, 'everything', 'Security', 'all'),
    ...targets.filter((target) => target.kind === TargetKind.NODE).map((node) => action({ word: 'Scan', change: { case: 'scan', value: { targets: [node.id] } } }, 'the node', 'Security')),
    action({ word: 'Check', change: { case: 'scan', value: { versionsOnly: true } } }, 'for new versions', 'Security'),
    action({ word: 'Check', change: { case: 'checkHardening', value: {} } }, 'the hardening', 'Security'),
    ...(services?.services ?? []).flatMap((service) => powerOfService(service).map((offer) => action(offer, service.name, 'System service', service.description))),
  ]
}

/** What apps, containers, and the node write. An app with one container writes what that one does. */
function logsIn({ workloads }: Known): Find[] {
  const { apps, platform, unmanaged } = workloads ?? { apps: [], platform: [], unmanaged: [] }
  const logOf = (title: string, kind: string, link: LinkProps, ...words: string[]) => place({ title: `Log of ${title}`, kind, link, log: true }, 'logs', ...words)
  const ofContainer = (title: string, kind: string, name: string) => logOf(title, kind, { to: '/containers/$name/logs', params: { name } }, name)
  return [
    ...apps.map(({ name, title }) => logOf(title, 'App', { to: '/apps/$name/logs', params: { name } })),
    ...platform.flatMap(({ title, containers }) => containers.map(({ name }) => ofContainer(containers.length === 1 ? title : name, 'Platform service', name))),
    ...apps.filter(({ containers }) => containers.length > 1).flatMap(({ containers }) => containers.map(({ name }) => ofContainer(name, 'Container', name))),
    ...unmanaged.map(({ name }) => ofContainer(name, 'Container', name)),
    logOf('the node', 'Node', { to: '/nodes/log' }),
  ]
}

/** Each vulnerability once, however many packages have it, and each package with all that it has. */
function vulnerabilitiesIn({ vulnerabilities, accepted }: ListVulnerabilitiesResponse): Find[] {
  const packages = new Map<string, Set<string>>()
  const ids = new Map<string, Set<string>>(accepted.map(({ id }) => [id, new Set()]))
  const add = (map: Map<string, Set<string>>, key: string, value: string) => map.set(key, (map.get(key) ?? new Set()).add(value))
  for (const item of vulnerabilities) {
    add(packages, item.package, item.id)
    add(ids, item.id, item.package)
  }
  return [
    ...[...packages].map(([name, ids]) => place({ title: name, kind: 'Package', detail: count(ids.size, 'CVE'), link: { to: '/security/cves', search: { text: name } } })),
    ...[...ids].map(([id, packages]) => place({ title: id, kind: 'CVE', detail: [...packages].join(', ') || 'accepted', link: { to: '/security/cves', search: packages.size > 0 ? { open: id } : { only: 'accepted', open: id } } })),
  ]
}

/** Everything that somebody can go to or do. Apps and pages come first. */
export function findsIn(pages: Place[], known: Known): Find[] {
  const { workloads, network, secrets, people, jobs, playbooks, services, volumes, images, security } = known
  const { apps, platform, unmanaged } = workloads ?? { apps: [], platform: [], unmanaged: [] }
  return [
    ...pages.map((page) => place(page, page.kind)),
    ...apps.map((app) => workloadPlace(app, true)),
    ...platform.map((service) => workloadPlace(service, false)),
    ...actionsIn(known),
    ...apps.flatMap((app) => app.containers.map(({ name }) => containerPlace(name, app.title))),
    // The page of a service with one container is that of the container.
    ...platform.filter((service) => service.containers.length > 1).flatMap((service) => service.containers.map(({ name }) => containerPlace(name, service.title))),
    ...unmanaged.map(({ name }) => containerPlace(name)),
    ...(network?.addresses ?? []).flatMap(({ route, title }) =>
      // Nobody can change the addresses of Nodekeep itself.
      route ? [place({ title: route.host, kind: 'Address', detail: title, link: isAdded(route) ? { to: '/network/address', search: { host: route.host } } : { to: '/network/addresses' } })] : [],
    ),
    ...(secrets?.secrets ?? []).map((secret) => place({ title: secret.name, kind: 'Secret', detail: secret.owner, link: { to: '/secrets', search: { open: keyOfSecret(secret) } } })),
    ...(people?.people ?? []).filter((person) => !person.keptUntil).map(({ id, name, username, email }) => place({ title: name, kind: 'Person', detail: email || username, link: { to: '/people/$id', params: { id } } }, username)),
    ...(jobs?.jobs ?? []).map(({ name, settings }) => place({ title: settings?.title || name, kind: 'Job', link: { to: '/automation/job', search: { name } } })),
    ...(playbooks?.playbooks ?? []).map((playbook) => place({ title: nameOfPlaybook(playbook), kind: 'Playbook', detail: playbook.description && playbook.name, link: { to: '/automation/playbook', search: { name: playbook.name } } })),
    ...(services?.services ?? []).map(({ name, description }) => place({ title: name, kind: 'System service', detail: description, link: { to: '/nodes/services', search: { open: name } } })),
    ...(volumes?.volumes ?? []).map(({ name, app, hasFiles }) =>
      place({ title: shortName(name), kind: 'Volume', detail: app, link: hasFiles ? { to: '/storage/files', search: { volume: name } } : { to: '/storage/volumes' } }, name),
    ),
    ...(images?.images ?? []).map((image) => place({ title: image.title, kind: 'Image', link: { to: '/storage/images', search: { text: image.title } } }, ...image.names)),
    ...(security ? vulnerabilitiesIn(security) : []),
    ...logsIn(known),
  ]
}

/** Tells whether each term is in the words, or names the kind, such as "secret". */
const hasAll = (terms: string[], { words, kind }: Find) => terms.every((term) => words.includes(term) || kind.toLowerCase().split(' ').includes(term))

/** Tells whether the terms mean an action: at least one begins its word, and the others are in what it is about. */
function means(terms: string[], find: Find, word: Word) {
  const parts = word.toLowerCase().split(' ')
  // Some write "backup".
  if (parts.length > 1) parts.push(parts.join(''))
  const others = terms.filter((term) => !parts.some((part) => part.startsWith(term)))
  return others.length < terms.length && hasAll(others, find)
}

/** What fits a text: first what has this very title, and then what begins with it. */
export function matching(all: Find[], text: string): Find[] {
  const wanted = text.trim().toLowerCase()
  if (!wanted) return []
  const terms = wanted.split(/\s+/)
  const ranks: [Find[], Find[], Find[]] = [[], [], []]
  for (const find of all) {
    if (!('word' in find ? means(terms, find, find.word) : hasAll(terms, find))) continue
    const title = find.title.toLowerCase()
    ranks[title === wanted ? 0 : title.startsWith(wanted) ? 1 : 2].push(find)
  }
  return ranks.flat()
}

/** The groups that the search shows what it has found in. */
export type Group = 'Places' | 'Actions' | 'Logs'

const groupOf = (find: Find): Group => ('word' in find ? 'Actions' : find.log ? 'Logs' : 'Places')

/** How many of each group are shown if there are more of all of them. */
const most: Record<Group, number> = { Places: 7, Actions: 5, Logs: 2 }
const mostTogether = 12

/** Sorts what a text has found into groups. The group with what fits best comes first, and all of them together fit on a screen. */
export function grouped(found: Find[]): { group: Group; finds: Find[] }[] {
  const groups = new Map<Group, Find[]>()
  for (const find of found) {
    const group = groupOf(find)
    const finds = groups.get(group)
    if (finds) finds.push(find)
    else groups.set(group, [find])
  }
  // What one group leaves is there for the others.
  let left = mostTogether - [...groups].reduce((sum, [group, finds]) => sum + Math.min(finds.length, most[group]), 0)
  return [...groups].map(([group, finds]) => {
    const length = Math.min(finds.length, most[group] + Math.max(left, 0))
    left -= Math.max(length - most[group], 0)
    return { group, finds: finds.slice(0, length) }
  })
}
