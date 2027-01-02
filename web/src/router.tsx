import { createRootRoute, createRoute, createRouter, redirect, retainSearchParams } from '@tanstack/react-router'
import { newPlaceOf } from './moved'
import { AcceptVulnerabilities } from './pages/accept-cves'
import { AcceptHardening } from './pages/accept-rules'
import { AddAppPage } from './pages/add-app'
import { AddJobPage } from './pages/add-job'
import { AddPlaybookPage } from './pages/add-playbook'
import { AppDataPage } from './pages/app-data'
import { AppHistoryPage } from './pages/app-history'
import { AppLogsPage } from './pages/app-logs'
import { AppNetworkPage } from './pages/app-network'
import { AppOverviewPage } from './pages/app-overview'
import { AppSecurityPage } from './pages/app-security'
import { AppSettingsPage } from './pages/app-settings'
import { ChangeSource, ChangeValues } from './pages/app-settings-forms'
import { JobsPage } from './pages/automation'
import { BackupFilesPage } from './pages/backup-files'
import { BackupTargetPage } from './pages/backup-target'
import { BackupsPage } from './pages/backups'
import { ComposePage } from './pages/compose'
import { ContainerLogsPage, ContainerOverviewPage, ContainerSecurityPage, ContainerTerminalPage } from './pages/container'
import { FirewallPage } from './pages/firewall'
import { RulePanel } from './pages/firewall-rule'
import { FilesPage } from './pages/files'
import { HardeningPage } from './pages/hardening'
import { readHardeningFilter } from './pages/hardening-filter'
import { HistoryPage } from './pages/history'
import { readHistoryFilter } from './pages/history-filter'
import { VulnerabilitiesPage } from './pages/cve-list'
import { DatabasePage } from './pages/database'
import { DnsPage, NamePanel, ResolverPanel } from './pages/dns'
import { DomainPage } from './pages/domain'
import { EmailPage } from './pages/email'
import { ChangeJob, JobPage } from './pages/job'
import { readLogFilter, readNodeLogFilter } from './pages/log-filter'
import { MailServerPage } from './pages/mail-server'
import { MessagesPage } from './pages/messages'
import { MoveDataPage } from './pages/move-data'
import { NetworkPage } from './pages/network'
import { NodeLogPage, NodePage } from './pages/node'
import { ServicesPage } from './pages/node-services'
import { readServiceFilter } from './pages/service-filter'
import { StoragePage } from './pages/node-storage'
import { isRole, type RoleName } from './pages/images'
import { ImagesPage } from './pages/images-page'
import { VolumesPage } from './pages/volumes'
import { AddKey, AddressPanel, NamePanel as NodeNamePanel, SystemPage } from './pages/node-system'
import { NodeTerminalPage, RecordingPage } from './pages/node-terminal'
import { OverviewPage } from './pages/overview'
import { GitHubPanel } from './pages/github'
import { AddGroup, ChangeGroup, GroupsPage } from './pages/groups'
import { AddPerson, PeoplePage, PersonPage } from './pages/people'
import { PatchesPage } from './pages/patch-list'
import { PlaybookPage, PlaybookValues } from './pages/playbook'
import { PlaybooksPage } from './pages/playbooks'
import { RestorePage } from './pages/restore'
import { AddressesPage, AddressPage } from './pages/routing'
import { AddSecret, ChangeSecret } from './pages/secret-forms'
import { SecretsPage } from './pages/secrets'
import { readFilter, searchText } from './pages/security-filter'
import { SecurityOverviewPage } from './pages/security-overview'
import { NodeSecurityPage } from './pages/node-security'
import { PlacePage } from './pages/security-place'
import { SettingsPage } from './pages/settings'
import { SignOfLife } from './pages/sign-of-life'
import { SignInPage } from './pages/sign-in'
import { TextFilePage } from './pages/text-file'
import { readSpan } from './pages/usage-span'
import { type Order, orders } from './pages/use-files'
import { ChangeVersionOf } from './pages/version'
import { VpnPage } from './pages/vpn'
import { AppsPage } from './pages/apps'
import { PlatformPage } from './pages/platform'
import { NotFound, Root } from './ui/root'
import { rememberPages } from './ui/way-back'

const text = (value: unknown) => (typeof value === 'string' ? value : undefined)
const texts = (value: unknown) => (Array.isArray(value) ? value.filter((entry) => typeof entry === 'string') : [])

const root = createRootRoute({
  component: Root,
  // The panel stays open from page to page. It has the run, and the tables have what is open in them, and their order.
  validateSearch: (search: Record<string, unknown>): { run?: string; open?: string; sort?: string } => ({ run: text(search.run), open: text(search.open), sort: text(search.sort) }),
  search: { middlewares: [retainSearchParams(['run'])] },
  beforeLoad: ({ location: { pathname, search, hash } }) => {
    const place = newPlaceOf(pathname, search, hash)
    // Only known addresses have types, and the other ones are not among them.
    if (place) throw redirect({ ...place, replace: true } as never)
  },
  notFoundComponent: NotFound,
})

const readAt = (search: Record<string, unknown>) => ({ volume: text(search.volume), folder: text(search.folder), path: text(search.path) })
const flag = (value: unknown) => (value === true ? true : undefined)

/** Pages with a form that opens in the panel, next to them. */
const names = createRoute({ getParentRoute: () => root, path: '/network/names', component: DnsPage })
const firewall = createRoute({ getParentRoute: () => root, path: '/network/firewall', component: FirewallPage })
const people = createRoute({ getParentRoute: () => root, path: '/people', component: PeoplePage })
const groups = createRoute({ getParentRoute: () => root, path: '/people/groups', component: GroupsPage })
const settings = createRoute({ getParentRoute: () => root, path: '/settings', component: SettingsPage })
const secrets = createRoute({ getParentRoute: () => root, path: '/secrets', component: SecretsPage, validateSearch: (search: Record<string, unknown>) => ({ text: searchText(search.text), of: search.of === 'apps' || search.of === 'platform' ? (search.of as 'apps' | 'platform') : undefined }) })
const vulnerabilities = createRoute({ getParentRoute: () => root, path: '/security/cves', component: VulnerabilitiesPage, validateSearch: readFilter })
const hardening = createRoute({ getParentRoute: () => root, path: '/security/hardening', component: HardeningPage, validateSearch: readHardeningFilter })
const system = createRoute({ getParentRoute: () => root, path: '/nodes/system', component: SystemPage })
const job = createRoute({ getParentRoute: () => root, path: '/automation/job', component: JobPage, validateSearch: (search: Record<string, unknown>) => ({ name: text(search.name) }) })
const playbook = createRoute({
  getParentRoute: () => root,
  path: '/automation/playbook',
  component: PlaybookPage,
  validateSearch: (search: Record<string, unknown>) => ({ name: text(search.name), version: typeof search.version === 'number' ? search.version : undefined }),
})

const appSettings = createRoute({ getParentRoute: () => root, path: '/apps/$name/settings', component: AppSettingsPage })
const container = createRoute({ getParentRoute: () => root, path: '/containers/$name', component: ContainerOverviewPage, validateSearch: readSpan })

const routes = root.addChildren([
  appSettings.addChildren([
    createRoute({ getParentRoute: () => appSettings, path: 'values', component: ChangeValues }),
    createRoute({ getParentRoute: () => appSettings, path: 'source', component: ChangeSource }),
    createRoute({ getParentRoute: () => appSettings, path: 'add-secret', component: AddSecret, validateSearch: (search: Record<string, unknown>) => ({ name: text(search.name) }) }),
    createRoute({ getParentRoute: () => appSettings, path: 'change-secret', component: ChangeSecret, validateSearch: (search: Record<string, unknown>) => ({ name: text(search.name) ?? '' }) }),
  ]),
  container.addChildren([
    createRoute({ getParentRoute: () => container, path: 'version', component: ChangeVersionOf }),
  ]),
  names.addChildren([
    createRoute({ getParentRoute: () => names, path: 'name', component: NamePanel, validateSearch: (search: Record<string, unknown>) => ({ old: text(search.old) }) }),
    createRoute({ getParentRoute: () => names, path: 'resolver', component: ResolverPanel }),
  ]),
  firewall.addChildren([
    createRoute({
      getParentRoute: () => firewall,
      path: 'rule',
      component: RulePanel,
      validateSearch: (search: Record<string, unknown>) => ({
        id: text(search.id),
        title: text(search.title),
        ports: typeof search.ports === 'number' ? String(search.ports) : text(search.ports),
        protocol: search.protocol === 1 || search.protocol === 2 ? search.protocol : undefined,
        address: text(search.address),
        block: flag(search.block),
      }),
    }),
  ]),
  people.addChildren([
    createRoute({ getParentRoute: () => people, path: 'add', component: AddPerson }),
  ]),
  groups.addChildren([
    createRoute({ getParentRoute: () => groups, path: 'add', component: AddGroup }),
    createRoute({ getParentRoute: () => groups, path: 'change', component: ChangeGroup, validateSearch: (search: Record<string, unknown>) => ({ group: text(search.group) ?? '' }) }),
  ]),
  secrets.addChildren([
    createRoute({
      getParentRoute: () => secrets,
      path: 'add',
      component: AddSecret,
      validateSearch: (search: Record<string, unknown>) => ({ path: text(search.path), name: text(search.name) }),
    }),
    createRoute({
      getParentRoute: () => secrets,
      path: 'change',
      component: ChangeSecret,
      validateSearch: (search: Record<string, unknown>) => ({ path: text(search.path) ?? '', name: text(search.name) ?? '' }),
    }),
  ]),
  vulnerabilities.addChildren([
    createRoute({ getParentRoute: () => vulnerabilities, path: 'accept', component: AcceptVulnerabilities, validateSearch: (search: Record<string, unknown>) => ({ ids: texts(search.ids), targets: texts(search.targets) }) }),
  ]),
  hardening.addChildren([
    createRoute({ getParentRoute: () => hardening, path: 'accept', component: AcceptHardening, validateSearch: (search: Record<string, unknown>) => ({ rules: texts(search.rules) }) }),
  ]),
  system.addChildren([
    createRoute({ getParentRoute: () => system, path: 'add-key', component: AddKey }),
    createRoute({ getParentRoute: () => system, path: 'name', component: NodeNamePanel }),
    createRoute({ getParentRoute: () => system, path: 'address', component: AddressPanel }),
  ]),
  job.addChildren([
    createRoute({ getParentRoute: () => job, path: 'change', component: ChangeJob, validateSearch: (search: Record<string, unknown>) => ({ part: search.part === 'when' || search.part === 'with' ? (search.part as 'when' | 'with') : undefined }) }),
  ]),
  playbook.addChildren([
    createRoute({ getParentRoute: () => playbook, path: 'values', component: PlaybookValues }),
  ]),
  createRoute({ getParentRoute: () => root, path: '/', component: OverviewPage }),
  createRoute({ getParentRoute: () => root, path: '/apps', component: AppsPage }),
  createRoute({ getParentRoute: () => root, path: '/add-app', component: AddAppPage, validateSearch: (search: Record<string, unknown>) => ({ container: text(search.container) }) }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name', component: AppOverviewPage, validateSearch: readSpan }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/security', component: AppSecurityPage }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/network', component: AppNetworkPage }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/data', component: AppDataPage }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/history', component: AppHistoryPage }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/compose', component: ComposePage, validateSearch: (search: Record<string, unknown>) => ({ repository: flag(search.repository) }) }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/database', component: DatabasePage, validateSearch: (search: Record<string, unknown>) => ({ container: text(search.container) ?? '' }) }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/logs', component: AppLogsPage, validateSearch: readLogFilter }),
  createRoute({ getParentRoute: () => root, path: '/containers/$name/security', component: ContainerSecurityPage }),
  createRoute({ getParentRoute: () => root, path: '/containers/$name/logs', component: ContainerLogsPage, validateSearch: readLogFilter }),
  createRoute({ getParentRoute: () => root, path: '/containers/$name/terminal', component: ContainerTerminalPage }),
  createRoute({ getParentRoute: () => root, path: '/nodes/platform', component: PlatformPage }),
  createRoute({ getParentRoute: () => root, path: '/storage/images', component: ImagesPage, validateSearch: (search: Record<string, unknown>): { text?: string; role?: RoleName } => ({ text: searchText(search.text), role: isRole(search.role) ? search.role : undefined }) }),
  createRoute({ getParentRoute: () => root, path: '/storage/volumes', component: VolumesPage }),
  createRoute({
    getParentRoute: () => root,
    path: '/storage/files',
    component: FilesPage,
    validateSearch: (search: Record<string, unknown>) => ({ ...readAt(search), app: text(search.app), order: typeof search.order === 'string' && search.order in orders ? (search.order as Order) : undefined }),
  }),
  createRoute({ getParentRoute: () => root, path: '/storage/files/text', component: TextFilePage, validateSearch: (search: Record<string, unknown>) => ({ ...readAt(search), shown: text(search.shown) }) }),
  createRoute({ getParentRoute: () => root, path: '/network/addresses', component: AddressesPage, validateSearch: (search: Record<string, unknown>) => ({ from: search.from === 'internet' || search.from === 'home' ? search.from : undefined }) }),
  createRoute({
    getParentRoute: () => root,
    path: '/network/address',
    component: AddressPage,
    validateSearch: (search: Record<string, unknown>) => ({ host: text(search.host), app: text(search.app) }),
  }),
  createRoute({ getParentRoute: () => root, path: '/network/domain', component: DomainPage }),
  createRoute({ getParentRoute: () => root, path: '/network', component: NetworkPage }),
  createRoute({ getParentRoute: () => root, path: '/people/$id', component: PersonPage }),
  // Its page has no menu, so the root shows it.
  createRoute({ getParentRoute: () => root, path: '/start' }),
  createRoute({ getParentRoute: () => root, path: '/security', component: SecurityOverviewPage, validateSearch: (search: Record<string, unknown>) => ({ ...readFilter(search), map: flag(search.map), clean: flag(search.clean), days: search.days === 90 || search.days === 365 ? (search.days as 90 | 365) : undefined }) }),
  createRoute({ getParentRoute: () => root, path: '/security/place', component: PlacePage, validateSearch: (search: Record<string, unknown>) => ({ id: text(search.id) ?? '' }) }),
  createRoute({ getParentRoute: () => root, path: '/security/patches', component: PatchesPage, validateSearch: readFilter }),
  createRoute({ getParentRoute: () => root, path: '/backups', component: BackupsPage }),
  createRoute({ getParentRoute: () => root, path: '/backups/target', component: BackupTargetPage, validateSearch: (search: Record<string, unknown>) => ({ second: flag(search.second) }) }),
  createRoute({ getParentRoute: () => root, path: '/backups/$name', component: RestorePage, validateSearch: (search: Record<string, unknown>) => ({ backup: text(search.backup), replace: flag(search.replace) }) }),
  createRoute({
    getParentRoute: () => root,
    path: '/backups/$name/files',
    component: BackupFilesPage,
    validateSearch: (search: Record<string, unknown>) => ({ backup: text(search.backup), part: text(search.part), path: text(search.path) }),
  }),
  createRoute({ getParentRoute: () => root, path: '/automation', component: JobsPage }),
  createRoute({ getParentRoute: () => root, path: '/automation/playbooks', component: PlaybooksPage }),
  createRoute({ getParentRoute: () => root, path: '/automation/add-job', component: AddJobPage, validateSearch: (search: Record<string, unknown>) => ({ template: text(search.template), playbook: text(search.playbook) }) }),
  createRoute({ getParentRoute: () => root, path: '/automation/add-playbook', component: AddPlaybookPage, validateSearch: (search: Record<string, unknown>) => ({ from: search.from === 'here' ? ('here' as const) : undefined }) }),
  createRoute({ getParentRoute: () => root, path: '/network/vpn', component: VpnPage }),
  createRoute({ getParentRoute: () => root, path: '/nodes', component: NodePage, validateSearch: readSpan }),
  createRoute({ getParentRoute: () => root, path: '/nodes/security', component: NodeSecurityPage }),
  createRoute({ getParentRoute: () => root, path: '/nodes/services', component: ServicesPage, validateSearch: readServiceFilter }),
  createRoute({ getParentRoute: () => root, path: '/storage', component: StoragePage, validateSearch: (search: Record<string, unknown>) => ({ disk: text(search.disk) }) }),
  createRoute({ getParentRoute: () => root, path: '/nodes/terminal', component: NodeTerminalPage }),
  createRoute({ getParentRoute: () => root, path: '/nodes/terminal/$id', component: RecordingPage }),
  createRoute({ getParentRoute: () => root, path: '/storage/move', component: MoveDataPage, validateSearch: (search: Record<string, unknown>) => ({ disk: text(search.disk), app: text(search.app) }) }),
  createRoute({ getParentRoute: () => root, path: '/nodes/log', component: NodeLogPage, validateSearch: readNodeLogFilter }),
  createRoute({ getParentRoute: () => root, path: '/history', component: HistoryPage, validateSearch: readHistoryFilter }),
  settings.addChildren([
    createRoute({ getParentRoute: () => settings, path: 'github', component: GitHubPanel }),
    createRoute({ getParentRoute: () => settings, path: 'sign-of-life', component: SignOfLife }),
  ]),
  createRoute({ getParentRoute: () => root, path: '/settings/messages', component: MessagesPage }),
  createRoute({ getParentRoute: () => root, path: '/settings/email', component: EmailPage }),
  createRoute({ getParentRoute: () => root, path: '/settings/mail-server', component: MailServerPage }),
  createRoute({
    getParentRoute: () => root,
    path: '/sign-in',
    component: SignInPage,
    validateSearch: (search: Record<string, unknown>) => ({ problem: text(search.problem), return_to: text(search.return_to) }),
  }),
])

export const router = createRouter({ routeTree: routes, scrollRestoration: true })
rememberPages(router.history)

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
