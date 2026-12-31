import { createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { AddAppPage } from './pages/add-app'
import { AppEmailPage } from './pages/app-email'
import { AppConfigurationPage, AppConnectionsPage, AppLogsPage, AppOverviewPage, AppVersionsPage } from './pages/app'
import { JobsPage, PlaybooksPage } from './pages/automation'
import { BackupFilesPage } from './pages/backup-files'
import { BackupTargetPage } from './pages/backup-target'
import { BackupsPage } from './pages/backups'
import { ComposePage } from './pages/compose'
import { ContainerLogsPage, ContainerOverviewPage, ContainerTerminalPage } from './pages/container'
import { ImagesPage, UnmanagedPage, VolumesPage } from './pages/docker'
import { BlockedPage, FirewallPage, FirewallRulePage } from './pages/firewall'
import { FilesPage } from './pages/files'
import { HardeningPage } from './pages/hardening'
import { readHardeningFilter } from './pages/hardening-filter'
import { HistoryPage } from './pages/history'
import { DatabasePage } from './pages/database'
import { DnsPage } from './pages/dns'
import { DomainPage } from './pages/domain'
import { EmailPage } from './pages/email'
import { JobPage } from './pages/job'
import { readLogFilter } from './pages/log-filter'
import { MailServerPage } from './pages/mail-server'
import { MessagesPage } from './pages/messages'
import { MoveDataPage } from './pages/move-data'
import { NodeLogPage, NodePage } from './pages/node'
import { ServicePage, ServicesPage } from './pages/node-services'
import { StoragePage } from './pages/node-storage'
import { AddKeyPage, SystemPage } from './pages/node-system'
import { NodeTerminalPage, RecordingPage } from './pages/node-terminal'
import { OverviewPage } from './pages/overview'
import { AddPersonPage, PeoplePage, PersonPage } from './pages/people'
import { PlaybookPage } from './pages/playbook'
import { RestorePage } from './pages/restore'
import { AddressesPage, AddressPage } from './pages/routing'
import { RunPage } from './pages/run'
import { AddSecretPage, SecretAccessPage, SecretListPage, SecretPage, SecretReadsPage, VaultPage } from './pages/secrets'
import { AcceptedPage, PatchesPage, VulnerabilitiesPage } from './pages/security'
import { readFilter, searchText } from './pages/security-filter'
import { SecurityOverviewPage } from './pages/security-overview'
import { PlacePage } from './pages/security-place'
import { SettingsPage } from './pages/settings'
import { SignInPage } from './pages/sign-in'
import { StartPage } from './pages/start'
import { TextFilePage } from './pages/text-file'
import { readSpan } from './pages/usage-span'
import { type Order, orders } from './pages/use-files'
import { VersionPage } from './pages/version'
import { VpnPage } from './pages/vpn'
import { VulnerabilityPage } from './pages/vulnerability'
import { AppsPage, PlatformPage } from './pages/workloads'
import { NotFound, Root } from './ui/root'
import { rememberPages } from './ui/way-back'

const root = createRootRoute({
  component: Root,
  notFoundComponent: NotFound,
})

const text = (value: unknown) => (typeof value === 'string' ? value : undefined)
const readAt = (search: Record<string, unknown>) => ({ volume: text(search.volume), folder: text(search.folder), path: text(search.path) })
const flag = (value: unknown) => (value === true ? true : undefined)

const routes = root.addChildren([
  createRoute({ getParentRoute: () => root, path: '/', component: OverviewPage, validateSearch: readSpan }),
  createRoute({ getParentRoute: () => root, path: '/apps', component: AppsPage }),
  createRoute({ getParentRoute: () => root, path: '/add-app', component: AddAppPage, validateSearch: (search: Record<string, unknown>) => ({ container: text(search.container) }) }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name', component: AppOverviewPage, validateSearch: readSpan }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/configuration', component: AppConfigurationPage }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/compose', component: ComposePage, validateSearch: (search: Record<string, unknown>) => ({ repository: flag(search.repository) }) }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/connections', component: AppConnectionsPage }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/database', component: DatabasePage, validateSearch: (search: Record<string, unknown>) => ({ container: text(search.container) ?? '' }) }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/logs', component: AppLogsPage, validateSearch: readLogFilter }),
  createRoute({ getParentRoute: () => root, path: '/apps/$name/versions', component: AppVersionsPage }),
  createRoute({ getParentRoute: () => root, path: '/containers/$name', component: ContainerOverviewPage, validateSearch: readSpan }),
  createRoute({ getParentRoute: () => root, path: '/containers/$name/version', component: VersionPage }),
  createRoute({ getParentRoute: () => root, path: '/containers/$name/logs', component: ContainerLogsPage, validateSearch: readLogFilter }),
  createRoute({ getParentRoute: () => root, path: '/containers/$name/terminal', component: ContainerTerminalPage }),
  createRoute({ getParentRoute: () => root, path: '/platform', component: PlatformPage }),
  createRoute({ getParentRoute: () => root, path: '/docker', component: ImagesPage, validateSearch: (search: Record<string, unknown>) => ({ text: searchText(search.text) }) }),
  createRoute({ getParentRoute: () => root, path: '/docker/volumes', component: VolumesPage }),
  createRoute({ getParentRoute: () => root, path: '/docker/unmanaged', component: UnmanagedPage }),
  createRoute({
    getParentRoute: () => root,
    path: '/files',
    component: FilesPage,
    validateSearch: (search: Record<string, unknown>) => ({ ...readAt(search), app: text(search.app), order: typeof search.order === 'string' && search.order in orders ? (search.order as Order) : undefined }),
  }),
  createRoute({ getParentRoute: () => root, path: '/files/text', component: TextFilePage, validateSearch: (search: Record<string, unknown>) => ({ ...readAt(search), run: text(search.run) }) }),
  createRoute({ getParentRoute: () => root, path: '/routing', component: AddressesPage, validateSearch: (search: Record<string, unknown>) => ({ from: search.from === 'internet' || search.from === 'home' ? search.from : undefined }) }),
  createRoute({
    getParentRoute: () => root,
    path: '/routing/address',
    component: AddressPage,
    validateSearch: (search: Record<string, unknown>) => ({ host: text(search.host), app: text(search.app) }),
  }),
  createRoute({ getParentRoute: () => root, path: '/routing/domain', component: DomainPage }),
  createRoute({ getParentRoute: () => root, path: '/dns', component: DnsPage }),
  createRoute({ getParentRoute: () => root, path: '/firewall', component: FirewallPage }),
  createRoute({ getParentRoute: () => root, path: '/firewall/blocked', component: BlockedPage }),
  createRoute({
    getParentRoute: () => root,
    path: '/firewall/rule',
    component: FirewallRulePage,
    validateSearch: (search: Record<string, unknown>) => ({
      id: text(search.id),
      title: text(search.title),
      ports: typeof search.ports === 'number' ? String(search.ports) : text(search.ports),
      protocol: search.protocol === 1 || search.protocol === 2 ? search.protocol : undefined,
      address: text(search.address),
      block: flag(search.block),
    }),
  }),
  createRoute({ getParentRoute: () => root, path: '/people', component: PeoplePage }),
  createRoute({ getParentRoute: () => root, path: '/people/$id', component: PersonPage }),
  createRoute({ getParentRoute: () => root, path: '/add-person', component: AddPersonPage }),
  createRoute({ getParentRoute: () => root, path: '/start', component: StartPage }),
  createRoute({ getParentRoute: () => root, path: '/secrets', component: SecretListPage }),
  createRoute({ getParentRoute: () => root, path: '/secrets/access', component: SecretAccessPage }),
  createRoute({ getParentRoute: () => root, path: '/secrets/reads', component: SecretReadsPage, validateSearch: (search: Record<string, unknown>) => ({ problems: flag(search.problems) }) }),
  createRoute({ getParentRoute: () => root, path: '/secrets/vault', component: VaultPage }),
  createRoute({
    getParentRoute: () => root,
    path: '/secrets/add',
    component: AddSecretPage,
    validateSearch: (search: Record<string, unknown>) => ({ path: text(search.path), name: text(search.name) }),
  }),
  createRoute({
    getParentRoute: () => root,
    path: '/secrets/edit',
    component: SecretPage,
    validateSearch: (search: Record<string, unknown>) => ({ path: text(search.path) ?? '', name: text(search.name) ?? '' }),
  }),
  createRoute({ getParentRoute: () => root, path: '/security', component: SecurityOverviewPage, validateSearch: (search: Record<string, unknown>) => ({ ...readFilter(search), map: flag(search.map), place: text(search.place) }) }),
  createRoute({ getParentRoute: () => root, path: '/security/place', component: PlacePage, validateSearch: (search: Record<string, unknown>) => ({ id: text(search.id) ?? '' }) }),
  createRoute({ getParentRoute: () => root, path: '/security/patches', component: PatchesPage, validateSearch: readFilter }),
  createRoute({ getParentRoute: () => root, path: '/security/cves', component: VulnerabilitiesPage, validateSearch: readFilter }),
  createRoute({ getParentRoute: () => root, path: '/security/cves/$id', component: VulnerabilityPage }),
  createRoute({ getParentRoute: () => root, path: '/security/accepted', component: AcceptedPage, validateSearch: readFilter }),
  createRoute({ getParentRoute: () => root, path: '/security/hardening', component: HardeningPage, validateSearch: readHardeningFilter }),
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
  createRoute({ getParentRoute: () => root, path: '/automation/job', component: JobPage, validateSearch: (search: Record<string, unknown>) => ({ name: text(search.name) }) }),
  createRoute({
    getParentRoute: () => root,
    path: '/automation/playbook',
    component: PlaybookPage,
    validateSearch: (search: Record<string, unknown>) => ({ name: text(search.name), version: typeof search.version === 'number' ? search.version : undefined }),
  }),
  createRoute({ getParentRoute: () => root, path: '/vpn', component: VpnPage }),
  createRoute({ getParentRoute: () => root, path: '/nodes', component: NodePage, validateSearch: readSpan }),
  createRoute({ getParentRoute: () => root, path: '/nodes/system', component: SystemPage }),
  createRoute({ getParentRoute: () => root, path: '/nodes/add-key', component: AddKeyPage }),
  createRoute({ getParentRoute: () => root, path: '/nodes/services', component: ServicesPage, validateSearch: (search: Record<string, unknown>) => ({ text: searchText(search.text) }) }),
  createRoute({ getParentRoute: () => root, path: '/nodes/services/$name', component: ServicePage, validateSearch: readLogFilter }),
  createRoute({ getParentRoute: () => root, path: '/nodes/storage', component: StoragePage, validateSearch: (search: Record<string, unknown>) => ({ disk: text(search.disk) }) }),
  createRoute({ getParentRoute: () => root, path: '/nodes/terminal', component: NodeTerminalPage }),
  createRoute({ getParentRoute: () => root, path: '/nodes/terminal/$id', component: RecordingPage }),
  createRoute({ getParentRoute: () => root, path: '/nodes/storage/move', component: MoveDataPage, validateSearch: (search: Record<string, unknown>) => ({ disk: text(search.disk) }) }),
  createRoute({ getParentRoute: () => root, path: '/nodes/log', component: NodeLogPage, validateSearch: readLogFilter }),
  createRoute({ getParentRoute: () => root, path: '/history', component: HistoryPage, validateSearch: (search: Record<string, unknown>) => ({ text: searchText(search.text) }) }),
  createRoute({ getParentRoute: () => root, path: '/settings', component: SettingsPage }),
  createRoute({ getParentRoute: () => root, path: '/settings/messages', component: MessagesPage }),
  createRoute({ getParentRoute: () => root, path: '/settings/email', component: EmailPage }),
  createRoute({ getParentRoute: () => root, path: '/settings/mail-server', component: MailServerPage }),
  createRoute({ getParentRoute: () => root, path: '/settings/email/$app', component: AppEmailPage }),
  createRoute({ getParentRoute: () => root, path: '/runs/$id', component: RunPage }),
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
