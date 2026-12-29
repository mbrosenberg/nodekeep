import { useEffect, useRef, type ComponentType } from 'react'
import { AccountControls } from '../components/AccountControls'
import { Brand } from '../components/Brand'
import { Icon } from '../components/Icon'
import { Link } from '../components/Link'
import { Dot, LiveDot } from '../components/ui'
import { useAccount } from '../lib/account'
import { useLive, type Connection } from '../lib/live'
import { navigate } from '../lib/router'
import { PLATFORM_HOME, platformNav, primaryNav, resolveRoute, utilityNav, type NavItem, type View } from '../lib/routes'
import type { Tone } from '../lib/tones'
import { ActivityPage } from './ActivityPage'
import { AppsPage } from './AppsPage'
import { BackupsPage } from './BackupsPage'
import { FirewallPage } from './FirewallPage'
import { PlatformContainersPage } from './PlatformContainersPage'
import { PlatformHostPage } from './PlatformHostPage'
import { SecretsPage } from './SecretsPage'
import { SecurityPage } from './SecurityPage'
import { SettingsPage } from './SettingsPage'

const pages: Record<View, ComponentType> = {
  apps: AppsPage,
  security: SecurityPage,
  host: PlatformHostPage,
  containers: PlatformContainersPage,
  firewall: FirewallPage,
  backups: BackupsPage,
  secrets: SecretsPage,
  activity: ActivityPage,
  settings: SettingsPage,
}

const platformViews = platformNav.map((item) => item.view)

/** Whether a run is in progress, which the entry of the activity shows everywhere. */
function useRunning(): boolean {
  return Object.values(useLive().runs).some((run) => run.status === 'running')
}

function SideLink({ item, active, live = false }: { item: Pick<NavItem, 'path' | 'name' | 'icon'>; active: boolean; live?: boolean }) {
  return (
    <Link
      href={item.path}
      aria-current={active ? 'page' : undefined}
      className={`flex h-9 items-center gap-[11px] rounded-lg px-2.5 text-[13.5px] font-medium transition-colors ${
        active ? 'bg-raised text-ink ring-1 ring-muted/10 ring-inset' : 'text-muted hover:text-ink'
      }`}
    >
      <Icon name={item.icon} className={`size-4 ${active ? 'text-mint' : 'text-faint'}`} />
      {item.name}
      {live && (
        <span className="ml-auto flex items-center text-mint" title="A run is in progress">
          <LiveDot />
          <span className="sr-only">A run is in progress</span>
        </span>
      )}
    </Link>
  )
}

const connections: Record<Connection, { tone: Tone; label: string; detail: string }> = {
  live: { tone: 'ok', label: 'Live', detail: 'Updates arrive as they happen' },
  connecting: { tone: 'warn', label: 'Connecting', detail: 'Waiting for the event stream' },
  offline: { tone: 'fail', label: 'Offline', detail: 'The event stream is unavailable' },
}

/** Whether this page hears what happens on the host. It takes room only when it does not. */
function ConnectionState() {
  const { tone, label, detail } = connections[useLive().connection]
  return (
    <span role="status" title={detail} className="inline-flex items-center gap-1.5 text-[11.5px] font-medium whitespace-nowrap text-muted">
      <Dot tone={tone} />
      <span className={tone === 'ok' ? 'sr-only' : ''}>{label}</span>
    </span>
  )
}

function Sidebar({ view }: { view: View }) {
  const { launcher } = useAccount()
  const { host } = useLive()
  const running = useRunning()
  const hostname = host?.value.hostname ?? launcher?.instance?.hostname ?? launcher?.instance?.baseDomain
  return (
    <aside className="sticky top-0 hidden h-dvh flex-col self-start border-r border-line/80 bg-rail px-3 pb-3 lg:flex">
      <div className="flex h-[68px] shrink-0 items-center justify-between px-2">
        <Brand />
        <ConnectionState />
      </div>
      <nav aria-label="Admin" className="flex min-h-0 flex-1 flex-col overflow-y-auto">
        <ul className="mt-2 flex flex-col gap-0.5">
          {primaryNav.map((item) => (
            <li key={item.path}>
              <SideLink item={item} active={item.view === view} />
            </li>
          ))}
        </ul>
        <h2 id="nav-platform" className="mt-6 mb-2 px-2.5 text-[10.5px] font-semibold tracking-[0.1em] text-faint uppercase">
          Platform
        </h2>
        <ul aria-labelledby="nav-platform" className="flex flex-col gap-0.5">
          {platformNav.map((item) => (
            <li key={item.path}>
              <SideLink item={item} active={item.view === view} />
            </li>
          ))}
        </ul>
        <ul className="mt-auto flex flex-col gap-0.5 border-t border-line/60 pt-3">
          {utilityNav.map((item) => (
            <li key={item.path}>
              <SideLink item={item} active={item.view === view} live={item.view === 'activity' && running} />
            </li>
          ))}
          <li>
            <SideLink item={{ path: '/', name: 'Launcher', icon: 'home' }} active={false} />
          </li>
        </ul>
      </nav>
      <div className="mt-3 shrink-0">
        <AccountControls card detail={hostname} />
      </div>
    </aside>
  )
}

/** The views of the platform, on screens that have no sidebar. The row scrolls if it is too long. */
function PlatformPills({ view }: { view: View }) {
  const row = useRef<HTMLElement>(null)
  useEffect(() => {
    // Without this, the view that is open can be outside the visible part of the row.
    const active = row.current?.querySelector<HTMLElement>('[aria-current="page"]')
    if (row.current && active) row.current.scrollLeft = active.offsetLeft - (row.current.clientWidth - active.offsetWidth) / 2
  }, [view])
  return (
    <nav ref={row} aria-label="Platform" className="scroll-row gap-1.5 border-b border-line/60 px-3 py-2 lg:hidden">
      {platformNav.map((item) => {
        const active = item.view === view
        return (
          <Link
            key={item.path}
            href={item.path}
            aria-current={active ? 'page' : undefined}
            className={`inline-flex min-h-[44px] shrink-0 items-center rounded-[10px] border px-3.5 text-[13.5px] font-medium whitespace-nowrap ${
              active ? 'border-line-strong bg-raised text-ink' : 'border-transparent text-muted'
            }`}
          >
            {item.name}
          </Link>
        )
      })}
    </nav>
  )
}

/** The navigation of small screens: one entry for the platform, whose views are in the row above the page. */
function BottomBar({ view }: { view: View }) {
  const running = useRunning()
  const platform = platformViews.includes(view)
  const items: { item: Pick<NavItem, 'path' | 'name' | 'icon'>; active: boolean; live?: boolean }[] = [
    ...primaryNav.map((item) => ({ item, active: item.view === view })),
    { item: { path: PLATFORM_HOME, name: 'Platform', icon: 'platform' }, active: platform },
    ...utilityNav.map((item) => ({ item, active: item.view === view, live: item.view === 'activity' && running })),
  ]
  return (
    <nav
      aria-label="Admin"
      className="fixed inset-x-0 bottom-0 z-30 grid grid-cols-5 gap-0.5 border-t border-line bg-rail/95 px-1.5 pt-1.5 pb-[calc(6px+env(safe-area-inset-bottom))] backdrop-blur-md lg:hidden"
    >
      {items.map(({ item, active, live }) => (
        <Link
          key={item.path}
          href={item.path}
          aria-current={active ? 'page' : undefined}
          className={`relative flex min-h-[50px] min-w-0 flex-col items-center justify-center gap-1 rounded-[10px] text-[10.5px] font-semibold ${
            active ? 'bg-emerald/10 text-mint' : 'text-faint'
          }`}
        >
          <Icon name={item.icon} className="size-5" />
          <span className="max-w-full truncate px-0.5">{item.name}</span>
          {live && (
            <span className="absolute top-1.5 right-[calc(50%-18px)] text-mint">
              <LiveDot />
              <span className="sr-only">A run is in progress</span>
            </span>
          )}
        </Link>
      ))}
    </nav>
  )
}

export default function AdminShell({ path }: { path: string }) {
  const { user } = useAccount()
  // The parameters belong to the address that the browser shows, which is this one.
  const destination = resolveRoute(path, window.location.search)
  const redirect = 'redirect' in destination ? destination.redirect : undefined

  useEffect(() => {
    if (redirect !== undefined) navigate(redirect, { replace: true })
  }, [redirect])
  if (!('view' in destination)) return null

  const { view } = destination
  const View = pages[view]
  return (
    <div className="min-h-dvh lg:grid lg:grid-cols-[232px_minmax(0,1fr)]">
      <Sidebar view={view} />

      <div className="flex min-w-0 flex-col pb-[calc(70px+env(safe-area-inset-bottom))] lg:pb-0">
        <header className="sticky top-0 z-20 flex h-[52px] items-center justify-between gap-2.5 border-b border-line/60 bg-canvas/90 px-3.5 backdrop-blur-[10px] lg:hidden">
          <div className="flex items-center gap-2.5">
            {/* The role switcher of the demo needs the space of the name. */}
            <Brand short={user.authentication.method === 'demo'} />
            <ConnectionState />
          </div>
          <AccountControls compact />
        </header>
        {platformViews.includes(view) && <PlatformPills view={view} />}
        <main className="min-w-0">
          <View />
        </main>
      </div>

      <BottomBar view={view} />
    </div>
  )
}
