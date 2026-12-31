import { Link, type LinkProps, useRouterState } from '@tanstack/react-router'
import { type MouseEvent, type ReactNode, useEffect, useState, useSyncExternalStore } from 'react'
import { flushSync } from 'react-dom'
import { useEvents } from '../api'
import type { GetLoadResponse, GetSessionResponse } from '../gen/nodekeep/v1/session_pb'
import { Button, ButtonLink, ChangeButton } from './action'
import logo from '../logo.svg'
import type { Place } from '../pages/finds'
import { partOf, useLoad } from '../pages/use-load'
import { useRelease } from '../pages/use-session'
import { Icon, type IconName } from './icons'
import { useNotice } from './notice-context'
import { Note } from './parts'
import { Search } from './search'
import { sections } from './sections'
import { toneTexts } from './tone'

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
      { title: 'VPN', icon: 'network', to: '/vpn' },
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

const pages: Place[] = [
  ...navigation.flatMap(({ title, entries }) => entries.map((entry) => ({ title: entry.title, kind: title ?? '', link: { to: entry.to } }))),
  // The first part of these two has the address of the entry in the menu.
  ...Object.values(sections).flatMap(({ title, tabs }) => tabs.filter((tab) => tab.title !== title && tab.title !== 'Overview').map((tab) => ({ ...tab, kind: title }))),
  { title: 'Settings', kind: 'Nodekeep', link: { to: '/settings' } },
  { title: 'Messages', kind: 'Settings', link: { to: '/settings/messages' } },
  { title: 'Email', kind: 'Settings', link: { to: '/settings/email' } },
]

const main = navigation.flatMap((group) => group.entries).filter((entry) => entry.main)

/** The name is always next to it. */
export const Logo = () => <img src={logo} alt="" width="28" height="28" className="flex-none" />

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

function Value({ name, full, children }: { name: string; full?: boolean; children: ReactNode }) {
  return (
    <span className="whitespace-nowrap">
      <span className="text-muted">{name}</span> <span className={full ? toneTexts.high : ''}>{children}</span>
      {full && <span className="sr-only"> nearly full</span>}
    </span>
  )
}

/** What the bar says about how busy the node is. */
function Load({ load }: { load: GetLoadResponse }) {
  const share = (name: string, part: number) => (
    <Value name={name} full={part >= load.nearlyFull}>
      {Math.round(part * 100)} %
    </Value>
  )
  return (
    <>
      {share('CPU', load.cpuPercent / 100)}
      {share('MEM', partOf(load.memoryUsedBytes, load.memoryTotalBytes))}
      <Link to="/nodes/storage" className="hover:decoration-ink decoration-transparent underline underline-offset-4">
        {share('DISK', partOf(load.diskUsedBytes, load.diskTotalBytes))}
      </Link>
      {load.temperatureCelsius !== undefined && <Value name="TEMP">{Math.round(load.temperatureCelsius)} °C</Value>}
    </>
  )
}

const wide = window.matchMedia('(min-width: 48rem)')
const watchWidth = (changed: () => void) => {
  wide.addEventListener('change', changed)
  return () => wide.removeEventListener('change', changed)
}

/** Whether the bar is shown. A phone has no space for it. */
const useWide = () => useSyncExternalStore(watchWidth, () => wide.matches)

function TopBar({ session }: { session: GetSessionResponse }) {
  const { data: load } = useLoad({ every: 10, enabled: useWide() })
  return (
    <header className="border-line flex min-h-[52px] items-center gap-5 border-b px-4 py-2 max-md:hidden md:px-8">
      <span className="flex items-center gap-2.5">
        <span aria-hidden="true" className={`size-2 rounded-full ${load ? 'bg-good' : 'bg-muted'}`} />
        {session.node?.name}
        <span className="text-muted whitespace-nowrap max-xl:hidden">{session.node?.operatingSystem}</span>
      </span>
      <Search id="search" pages={pages} shortcut="Ctrl K" />
      {load && <Load load={load} />}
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

/** Offers a newer version of Nodekeep. */
function Newer() {
  const { data } = useRelease()
  const here = useRouterState({ select: (state) => state.location.pathname })
  if (!data?.newer || here.startsWith('/runs/')) return null
  return (
    <Note tone="good" title={`Nodekeep ${data.newer} is there`} action={<ChangeButton word="Update" subject="Nodekeep" change={{ case: 'updateNodekeep', value: { version: data.newer } }} />}>
      You have {data.version}.{' '}
      <a href={data.notesUrl} target="_blank" rel="noreferrer" className="link">
        What is new
      </a>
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

/** Without a place in the history, which would come between a page and the one before it. */
const skip = (event: MouseEvent) => {
  event.preventDefault()
  document.getElementById('content')?.focus()
}

/** Goes to the search with Ctrl K. Without a bar at the top, it is in the menu. */
function useShortcut(setMenu: (open: boolean) => void) {
  useEffect(() => {
    const search = (event: KeyboardEvent) => {
      if (event.key.toLowerCase() !== 'k' || !(event.ctrlKey || event.metaKey)) return
      event.preventDefault()
      if (!wide.matches) flushSync(() => setMenu(true))
      document.getElementById(wide.matches ? 'search' : 'menu-search')?.focus()
    }
    window.addEventListener('keydown', search)
    return () => window.removeEventListener('keydown', search)
  }, [setMenu])
}

export function Shell({ session, children }: { session: GetSessionResponse; children: ReactNode }) {
  const [menu, setMenu] = useState(false)
  useShortcut(setMenu)
  useEvents()
  return (
    <div className="flex min-h-dvh">
      <a href="#content" onClick={skip} className="bg-primary text-on-primary sr-only z-50 rounded px-3 py-2 focus:not-sr-only focus:fixed focus:top-2 focus:left-2">
        Skip to the content
      </a>
      <div className="border-line bg-side sticky top-0 flex h-dvh w-[216px] flex-none overflow-y-auto border-r px-3 py-4 max-md:hidden">
        <Navigation session={session} />
      </div>
      <div className="flex min-w-0 flex-1 flex-col">
        <TopBar session={session} />
        <main id="content" tabIndex={-1} className="outline-none flex min-w-0 flex-1 flex-col gap-5.5 px-4 pt-5.5 pb-28 md:px-8 md:pb-10">
          <Waiting session={session} />
          <Newer />
          {children}
        </main>
      </div>
      {menu && (
        <div className="bg-side fixed inset-0 z-30 flex flex-col gap-5 overflow-y-auto px-4 pt-4 pb-28 md:hidden">
          <Search id="menu-search" pages={pages} onChosen={() => setMenu(false)} />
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
