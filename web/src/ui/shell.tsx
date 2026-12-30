import { Link, type LinkProps, useRouterState } from '@tanstack/react-router'
import { type ReactNode, useState, useSyncExternalStore } from 'react'
import { api, useCall, useEvents } from '../api'
import type { GetSessionResponse } from '../gen/nodekeep/v1/session_pb'
import { Button, ButtonLink } from './action'
import { Icon, type IconName } from './icons'
import { useNotice } from './notice-context'
import { Note } from './parts'
import { type Place, Search } from './search'

interface Entry {
  title: string
  icon: IconName
  to: LinkProps['to']
  /** Whether a phone shows it in its bar. The rest is behind "More". */
  main?: boolean
}

const navigation: { title?: string; entries: Entry[] }[] = [
  { entries: [{ title: 'Overview', icon: 'overview', to: '/', main: true }] },
  {
    title: 'Workloads',
    entries: [
      { title: 'Apps', icon: 'apps', to: '/apps', main: true },
      { title: 'Platform', icon: 'layers', to: '/platform', main: true },
      { title: 'Docker', icon: 'image', to: '/docker' },
    ],
  },
  {
    title: 'Network',
    entries: [
      { title: 'Routing', icon: 'route', to: '/routing' },
      { title: 'DNS', icon: 'globe', to: '/dns' },
      { title: 'Firewall', icon: 'firewall', to: '/firewall' },
    ],
  },
  {
    title: 'Access',
    entries: [
      { title: 'People', icon: 'users', to: '/people' },
      { title: 'Secrets', icon: 'key', to: '/secrets' },
    ],
  },
  {
    title: 'Protection',
    entries: [
      { title: 'Security', icon: 'security', to: '/security', main: true },
      { title: 'Backups', icon: 'backups', to: '/backups' },
    ],
  },
  {
    title: 'Operations',
    entries: [
      { title: 'Automation', icon: 'automation', to: '/automation' },
      { title: 'Nodes', icon: 'server', to: '/nodes' },
      { title: 'History', icon: 'history', to: '/history' },
    ],
  },
]

/** What the search finds besides the entries of the menu: the tabs of their pages. */
const within: Place[] = [
  { title: 'Volumes', kind: 'Docker', link: { to: '/docker/volumes' } },
  { title: 'Not managed', kind: 'Docker', link: { to: '/docker/unmanaged' } },
  { title: 'Domain and certificate', kind: 'Routing', link: { to: '/routing/domain' } },
  { title: 'Blocked', kind: 'Firewall', link: { to: '/firewall/blocked' } },
  { title: 'App access', kind: 'Secrets', link: { to: '/secrets/access' } },
  { title: 'Who read what', kind: 'Secrets', link: { to: '/secrets/reads' } },
  { title: 'Vault', kind: 'Secrets', link: { to: '/secrets/vault' } },
  { title: 'CVEs', kind: 'Security', link: { to: '/security/cves' } },
  { title: 'Accepted CVEs', kind: 'Security', link: { to: '/security/accepted' } },
  { title: 'Hardening', kind: 'Security', link: { to: '/security/hardening' } },
  { title: 'Playbooks', kind: 'Automation', link: { to: '/automation/playbooks' } },
  { title: 'System', kind: 'Nodes', link: { to: '/nodes/system' } },
  { title: 'Services', kind: 'Nodes', link: { to: '/nodes/services' } },
  { title: 'Storage', kind: 'Nodes', link: { to: '/nodes/storage' } },
  { title: 'Log', kind: 'Nodes', link: { to: '/nodes/log' } },
  { title: 'Settings', kind: 'Nodekeep', link: { to: '/settings' } },
  { title: 'Messages', kind: 'Settings', link: { to: '/settings/messages' } },
]
const pages: Place[] = [...navigation.flatMap(({ title, entries }) => entries.map((entry) => ({ title: entry.title, kind: title ?? '', link: { to: entry.to } }))), ...within]

const main = navigation.flatMap((group) => group.entries).filter((entry) => entry.main)

export function Logo() {
  return (
    <svg aria-hidden="true" width="26" height="26" viewBox="0 0 26 26" className="flex-none">
      <path d="M13 1.5l10 5.7v11.6L13 24.5 3 18.8V7.2z" className="fill-primary" />
      <path d="M8.5 17V9l9 8V9" fill="none" className="stroke-on-primary" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  )
}

function NavLink({ entry, onClick }: { entry: Entry; onClick?: () => void }) {
  return (
    <Link
      to={entry.to}
      onClick={onClick}
      className="text-muted hover:text-ink flex min-h-[34px] items-center gap-2.5 rounded-[7px] px-2.5 max-md:min-h-11"
      activeProps={{ className: 'bg-soft text-ink! font-semibold [&>svg]:text-primary' }}
    >
      <Icon name={entry.icon} />
      {entry.title}
    </Link>
  )
}

function Navigation({ session, onClick }: { session: GetSessionResponse; onClick?: () => void }) {
  return (
    <nav aria-label="Main" className="flex flex-1 flex-col gap-4.5">
      <div className="flex items-center gap-2.5 px-2 font-sans text-[15px] font-semibold">
        <Logo />
        Nodekeep
      </div>
      {navigation.map((group) => (
        <div key={group.title ?? ''} className="flex flex-col gap-0.5">
          {group.title && <h2 className="text-muted px-2.5 pb-1 font-mono text-xs font-normal">{group.title}</h2>}
          {group.entries.map((entry) => (
            <NavLink key={entry.title} entry={entry} onClick={onClick} />
          ))}
        </div>
      ))}
      <Account session={session} onClick={onClick} />
    </nav>
  )
}

function SignOut() {
  const notice = useNotice()
  const signOut = async () => {
    const response = await fetch('/auth/logout', { method: 'POST' }).catch(() => undefined)
    // The session still works, so nobody may believe that it has ended.
    if (response?.ok) window.location.assign('/sign-in')
    else notice('You are still signed in, because Nodekeep does not answer. Try it again.')
  }
  return <Button word="Sign out" onClick={() => void signOut()} />
}

function Account({ session, onClick }: { session: GetSessionResponse; onClick?: () => void }) {
  return (
    <div className="border-line mt-auto flex flex-col gap-3 border-t px-2.5 pt-4">
      <div className="-mx-2.5 flex flex-col gap-0.5">
        <NavLink entry={{ title: 'Your apps', icon: 'open', to: '/start' }} onClick={onClick} />
        <NavLink entry={{ title: 'Settings', icon: 'settings', to: '/settings' }} onClick={onClick} />
      </div>
      <p className="truncate">
        {session.user?.name}
        <span className="text-muted block truncate text-xs">{session.version && `Nodekeep ${session.version}`}</span>
      </p>
      <SignOut />
    </div>
  )
}

function Load({ name, value }: { name: string; value: string }) {
  return (
    <span className="whitespace-nowrap">
      <span className="text-muted">{name}</span> {value}
    </span>
  )
}

const percent = (used: bigint, total: bigint) => `${total > 0n ? Math.round((Number(used) / Number(total)) * 100) : 0} %`

const wide = window.matchMedia('(min-width: 48rem)')
const watchWidth = (changed: () => void) => {
  wide.addEventListener('change', changed)
  return () => wide.removeEventListener('change', changed)
}

/** Whether the bar is shown. A phone has no space for it. */
const useWide = () => useSyncExternalStore(watchWidth, () => wide.matches)

function TopBar({ session }: { session: GetSessionResponse }) {
  const { data: load } = useCall(['load'], (signal) => api.getLoad({}, { signal }), { every: 10, enabled: useWide() })
  return (
    <header className="border-line flex min-h-[52px] items-center gap-5 border-b px-4 py-2 max-md:hidden md:px-8">
      <span className="flex items-center gap-2.5">
        <span aria-hidden="true" className={`size-2 rounded-full ${load ? 'bg-good' : 'bg-muted'}`} />
        {session.node?.name}
        <span className="text-muted">{session.node?.operatingSystem}</span>
      </span>
      <Search pages={pages} />
      {load && (
        <>
          <Load name="CPU" value={`${Math.round(load.cpuPercent)} %`} />
          <Load name="MEM" value={percent(load.memoryUsedBytes, load.memoryTotalBytes)} />
          <Load name="DISK" value={percent(load.diskUsedBytes, load.diskTotalBytes)} />
          {load.temperatureCelsius !== undefined && <Load name="TEMP" value={`${Math.round(load.temperatureCelsius)} °C`} />}
        </>
      )}
    </header>
  )
}

/** Leads to a run that goes back by itself unless the user agrees to it. */
function Waiting({ session }: { session: GetSessionResponse }) {
  const here = useRouterState({ select: (state) => state.location.pathname })
  const run = session.waitingRun
  if (!run || here === `/runs/${run.id}`) return null
  return (
    <Note tone="high" title={`“${run.title}” waits for you`} action={<ButtonLink word="Continue" to="/runs/$id" params={{ id: run.id }} />}>
      It goes back by itself unless you agree to it.
    </Note>
  )
}

/** The frame for people who only use the apps. */
export function VisitorShell({ children }: { children: ReactNode }) {
  return (
    <>
      <header className="border-line flex min-h-[52px] items-center gap-2.5 border-b px-4 py-2 font-sans text-[15px] font-semibold md:px-8">
        <Logo />
        <span className="flex-1">Nodekeep</span>
        <SignOut />
      </header>
      <main id="content" className="mx-auto flex w-full max-w-5xl flex-col gap-5.5 px-4 py-8 md:px-8">
        {children}
      </main>
    </>
  )
}

export function Shell({ session, children }: { session: GetSessionResponse; children: ReactNode }) {
  const [menu, setMenu] = useState(false)
  useEvents()
  return (
    <div className="flex min-h-dvh">
      <a href="#content" className="bg-primary text-on-primary sr-only z-50 rounded px-3 py-2 focus:not-sr-only focus:fixed focus:top-2 focus:left-2">
        Skip to the content
      </a>
      <div className="border-line bg-side sticky top-0 flex h-dvh w-[216px] flex-none overflow-y-auto border-r px-3 py-4 max-md:hidden">
        <Navigation session={session} />
      </div>
      <div className="flex min-w-0 flex-1 flex-col">
        <TopBar session={session} />
        <main id="content" className="flex min-w-0 flex-1 flex-col gap-5.5 px-4 pt-5.5 pb-28 md:px-8 md:pb-10">
          <Waiting session={session} />
          {children}
        </main>
      </div>
      {menu && (
        <div className="bg-side fixed inset-0 z-30 flex overflow-y-auto px-4 pt-6 pb-28 md:hidden">
          <Navigation session={session} onClick={() => setMenu(false)} />
        </div>
      )}
      <nav aria-label="Phone" className="border-line bg-side fixed inset-x-0 bottom-0 z-40 flex border-t pb-[env(safe-area-inset-bottom)] md:hidden">
        {main.map((entry) => (
          <Link
            key={entry.title}
            to={entry.to}
            onClick={() => setMenu(false)}
            className="text-muted flex min-h-16 flex-1 flex-col items-center justify-center gap-1.5 text-xs"
            activeProps={{ className: 'text-primary!' }}
          >
            <Icon name={entry.icon} size={19} />
            {entry.title}
          </Link>
        ))}
        <button
          type="button"
          aria-expanded={menu}
          onClick={() => setMenu(!menu)}
          className={`flex min-h-16 flex-1 flex-col items-center justify-center gap-1.5 text-xs ${menu ? 'text-primary' : 'text-muted'}`}
        >
          <Icon name={menu ? 'close' : 'more'} size={19} />
          More
        </button>
      </nav>
    </div>
  )
}
