import { Link, type LinkProps, useRouterState } from '@tanstack/react-router'
import { type MouseEvent, type ReactNode, useEffect, useState } from 'react'
import { flushSync } from 'react-dom'
import { useEvents } from '../api'
import type { GetLoadResponse, GetSessionResponse } from '../gen/nodekeep/v1/session_pb'
import { Button, ButtonLink, ChangeButton } from './action'
import logo from '../logo.svg'
import type { Place } from '../pages/finds'
import { partOf, useLoad } from '../pages/use-load'
import { useRelease } from '../pages/use-session'
import { Icon, type IconName } from './icons'
import { Mark } from './mark'
import { useNotice } from './notice-context'
import { Note } from './parts'
import { Search } from './search'
import { sections } from './sections'
import { isWide, useWide } from './use-wide'

interface Entry {
  title: string
  icon: IconName
  to: LinkProps['to']
  /** Whether a phone shows it in its bar. The rest is behind "More". */
  main?: boolean
}

const navigation: { title?: string; entries: Entry[] }[] = [
  { entries: [{ title: 'Overview', icon: 'gauge', to: '/', main: true }] },
  {
    title: 'Workloads',
    entries: [
      { title: 'Apps', icon: 'apps', to: '/apps', main: true },
      { title: 'Platform', icon: 'layers', to: '/platform', main: true },
      { title: 'Docker', icon: 'box', to: '/docker' },
      { title: 'Files', icon: 'folder', to: '/files' },
    ],
  },
  {
    title: 'Network',
    entries: [
      { title: 'Routing', icon: 'route', to: '/routing' },
      { title: 'DNS', icon: 'globe', to: '/dns' },
      { title: 'Firewall', icon: 'wall', to: '/firewall' },
      { title: 'VPN', icon: 'mesh', to: '/vpn' },
    ],
  },
  {
    title: 'Access',
    entries: [
      { title: 'People', icon: 'person', to: '/people' },
      { title: 'Secrets', icon: 'key', to: '/secrets' },
    ],
  },
  {
    title: 'Protection',
    entries: [
      { title: 'Security', icon: 'shield', to: '/security', main: true },
      { title: 'Backups', icon: 'archive', to: '/backups' },
    ],
  },
  {
    title: 'Operations',
    entries: [
      { title: 'Automation', icon: 'steps', to: '/automation' },
      { title: 'Nodes', icon: 'units', to: '/nodes' },
      { title: 'History', icon: 'list', to: '/history' },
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
export const Logo = ({ size = 24 }: { size?: number }) => <img src={logo} alt="" width={size} height={size} className="flex-none" />

function NavLink({ entry, onClick }: { entry: Entry; onClick?: () => void }) {
  return (
    <Link
      to={entry.to}
      onClick={onClick}
      className="text-bone-2 hover:bg-ground-2 [&>svg]:text-bone-3 flex min-h-[30px] items-center gap-2 rounded-md px-2.5 font-medium max-md:min-h-11"
      activeProps={{ className: 'bg-ground-3! text-bone-1! [&>svg]:text-bone-1!' }}
    >
      <Icon name={entry.icon} />
      {entry.title}
    </Link>
  )
}

function Navigation({ session, onClick }: { session: GetSessionResponse; onClick?: () => void }) {
  return (
    <nav aria-label="Main" className="flex flex-1 flex-col gap-3">
      <div className="flex items-center gap-1.5 px-1.5 text-[15px] font-semibold [font-stretch:112%]">
        <Logo />
        Nodekeep
      </div>
      {navigation.map((group) => (
        <div key={group.title ?? ''} className="flex flex-col gap-px">
          {group.title && <h2 className="type-small text-bone-3 px-2.5 pb-1">{group.title}</h2>}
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
  return <Button word="Sign out" className="-ml-2 self-start" onClick={() => void signOut()} />
}

function Account({ session, onClick }: { session: GetSessionResponse; onClick?: () => void }) {
  return (
    <div className="border-rule-1 mt-auto flex flex-col gap-2 border-t px-2.5 pt-3">
      <div className="-mx-2.5 flex flex-col gap-px">
        <NavLink entry={{ title: 'Your apps', icon: 'out', to: '/start' }} onClick={onClick} />
        <NavLink entry={{ title: 'Settings', icon: 'sliders', to: '/settings' }} onClick={onClick} />
      </div>
      <p className="truncate font-medium">
        {session.user?.name}
        <span className="second-line truncate">{session.version && `Nodekeep ${session.version}`}</span>
      </p>
      <SignOut />
    </div>
  )
}

function Value({ name, full, children }: { name: string; full?: boolean; children: ReactNode }) {
  return (
    <span className="whitespace-nowrap">
      <span className="text-bone-3">{name}</span> <span className={full ? 'text-orange' : ''}>{children}</span>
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
      <Link to="/nodes/storage" className="hover:decoration-bone-1 decoration-transparent underline underline-offset-3">
        {share('DISK', partOf(load.diskUsedBytes, load.diskTotalBytes))}
      </Link>
      {load.temperatureCelsius !== undefined && <Value name="TEMP">{Math.round(load.temperatureCelsius)} °C</Value>}
    </>
  )
}

function TopBar({ session }: { session: GetSessionResponse }) {
  // A phone has no space for the bar.
  const { data: load } = useLoad({ every: 10, enabled: useWide() })
  return (
    <header className="border-rule-1 flex min-h-12 items-center gap-5 border-b px-4 py-2 max-md:hidden md:px-8">
      <span className="flex items-center gap-2.5">
        <Mark kind={load ? 'good' : 'none'} />
        {session.node?.name}
        <span className="text-bone-3 whitespace-nowrap max-xl:hidden">{session.node?.operatingSystem}</span>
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
    <Note mark="look" title={`“${run.title}” waits for you`} action={<ButtonLink word="Continue" to="/runs/$id" params={{ id: run.id }} />}>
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
    <Note mark="better" title={`Nodekeep ${data.newer} is there`} action={<ChangeButton word="Update" subject="Nodekeep" change={{ case: 'updateNodekeep', value: { version: data.newer } }} />}>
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
      <header className="border-rule-1 flex min-h-12 items-center gap-1.5 border-b px-4 py-2 md:px-8">
        <Logo />
        <span className="flex-1 text-[15px] font-semibold [font-stretch:112%]">Nodekeep</span>
        <SignOut />
      </header>
      <main id="content" className="mx-auto flex w-full max-w-5xl flex-col gap-6 px-4 py-8 md:px-8">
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
      if (!isWide()) flushSync(() => setMenu(true))
      document.getElementById(isWide() ? 'search' : 'menu-search')?.focus()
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
      <a href="#content" onClick={skip} className="bg-bone-1 text-ground-1 sr-only z-50 rounded-md px-3 py-2 focus:not-sr-only focus:fixed focus:top-2 focus:left-2">
        Skip to the content
      </a>
      <div className="border-rule-1 sticky top-0 flex h-dvh w-[216px] flex-none overflow-y-auto border-r px-3 py-3 max-md:hidden">
        <Navigation session={session} />
      </div>
      <div className="flex min-w-0 flex-1 flex-col">
        <TopBar session={session} />
        <main id="content" tabIndex={-1} className="outline-none flex min-w-0 flex-1 flex-col gap-6 px-4 pt-6 pb-28 md:px-8 md:pt-8 md:pb-16">
          <Waiting session={session} />
          <Newer />
          {children}
        </main>
      </div>
      {menu && (
        <div className="bg-ground-1 fixed inset-0 z-30 flex flex-col gap-5 overflow-y-auto px-4 pt-4 pb-28 md:hidden">
          <Search id="menu-search" pages={pages} onChosen={() => setMenu(false)} />
          <Navigation session={session} onClick={() => setMenu(false)} />
        </div>
      )}
      <nav aria-label="Phone" className="border-rule-1 bg-ground-1 fixed inset-x-0 bottom-0 z-40 flex border-t pb-[env(safe-area-inset-bottom)] md:hidden">
        {main.map((entry) => (
          <Link
            key={entry.title}
            to={entry.to}
            onClick={() => setMenu(false)}
            className="text-bone-3 flex min-h-14 flex-1 flex-col items-center justify-center gap-1 text-[11px] leading-[14px] font-medium"
            activeProps={{ className: 'text-bone-1!' }}
          >
            <Icon name={entry.icon} size={20} />
            {entry.title}
          </Link>
        ))}
        <button
          type="button"
          aria-expanded={menu}
          onClick={() => setMenu(!menu)}
          className={`flex min-h-14 flex-1 flex-col items-center justify-center gap-1 text-[11px] leading-[14px] font-medium ${menu ? 'text-bone-1' : 'text-bone-3'}`}
        >
          <Icon name={menu ? 'close' : 'more'} size={20} />
          More
        </button>
      </nav>
    </div>
  )
}
