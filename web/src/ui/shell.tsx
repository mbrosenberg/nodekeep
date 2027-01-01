import { Link, type LinkProps, useRouterState } from '@tanstack/react-router'
import { type MouseEvent, type ReactNode, type Ref, useEffect, useMemo, useRef, useState } from 'react'
import type { GetSessionResponse } from '../gen/nodekeep/v1/session_pb'
import { useWorkloads } from '../pages/use-workloads'
import { isRestarting, useActivity } from '../runs'
import { Above } from './above'
import { Account } from './account'
import { ActivityButton, ActivityLine } from './activity'
import { Announcer } from './announcer'
import { Icon, type IconName } from './icons'
import { Name } from './logo'
import { WarningMark } from './mark'
import { Panel } from './panel'
import { useOpenForm, useShownRun } from './panel-state'
import { PhoneLine } from './phone-line'
import { Search } from './search'
import { type EntryName, entries, entryOf, groups, tabsOf } from './sections'
import { Sheet } from './sheet'
import { useMarks } from './use-marks'
import { useWide } from './use-wide'

/** The entry that the open page belongs to. A container is a part of an app or of the platform. */
function useEntry() {
  const pathname = useRouterState({ select: (state) => state.location.pathname })
  const container = pathname.startsWith('/containers/') ? decodeURIComponent(pathname.split('/')[2] ?? '') : undefined
  const { data } = useWorkloads({ enabled: container !== undefined })
  const isPlatform = container !== undefined && data?.platform.some(({ containers }) => containers.some(({ name }) => name === container))
  return { pathname, entry: isPlatform ? 'nodes' : entryOf(pathname) }
}

/** Opens a page without the panel, which covers all of a phone. */
const closed = (link: LinkProps) => ({ ...link, search: { run: undefined } }) as LinkProps

interface EntryLinkProps {
  name: EntryName
  current?: EntryName
  /** For fingers, instead of a pointer. */
  large?: boolean
  quiet?: boolean
  onClick?: () => void
}

const smallEntry = 'min-h-[30px] gap-2 rounded-md px-2.5 hover:bg-ground-2'
const largeEntry = 'min-h-12 gap-3 rounded-lg px-3 text-[16px] leading-6'
const entryLook = (large = false, current = false, quiet = !large) =>
  `flex flex-none items-center font-medium ${large ? largeEntry : smallEntry} ${current ? 'bg-ground-3! text-bone-1 [&>svg]:text-bone-1' : `${quiet ? 'text-bone-2' : 'text-bone-1'} [&>svg]:text-bone-3`}`

function EntryLink({ name, current, large, quiet, onClick }: EntryLinkProps) {
  const { title, icon, link } = entries[name]
  const markOf = useMarks()
  return (
    <Link {...(large ? closed(link) : link)} onClick={onClick} activeOptions={{ exact: true, includeSearch: false }} aria-current={current === name ? 'page' : undefined} className={entryLook(large, current === name, quiet)}>
      <Icon name={icon} size={large ? 20 : 16} />
      {title}
      <WarningMark of={markOf(name)} className="ml-auto" />
    </Link>
  )
}

interface MenuProps {
  session: GetSessionResponse
  current?: EntryName
  large?: boolean
  onClick?: () => void
}

/** Everything that there is, with the account at the end. */
function Menu({ session, current, large, onClick }: MenuProps) {
  return (
    <nav aria-label="Main" className={`flex flex-1 flex-col ${large ? 'gap-3' : 'gap-4'}`}>
      {groups.map((group) => (
        <div key={group[0]} className={`flex flex-col ${large ? '' : 'gap-px'}`}>
          {group.map((name) => (
            <EntryLink key={name} name={name} current={current} large={large} onClick={onClick} />
          ))}
        </div>
      ))}
      <div className={`border-rule-1 mt-auto flex flex-col border-t ${large ? 'pt-3' : 'gap-px border-none'}`}>
        <EntryLink quiet name="settings" current={current} large={large} onClick={onClick} />
        <Link to="/start" onClick={onClick} className={entryLook(large, false, true)}>
          <Icon name="out" size={large ? 20 : 16} />
          Your apps
        </Link>
      </div>
      <Account name={session.user?.name ?? ''} large={large} className={`border-rule-1 border-t ${large ? 'px-3 pt-3' : '-mt-2 -mb-3 h-[49px] pr-1 pl-1.5'}`} />
    </nav>
  )
}

/** The top of a phone: what the product is, or the way to the page above. */
function TopLine({ pathname, entry, lineRef }: { pathname: string; entry?: EntryName; lineRef: Ref<HTMLDivElement> }) {
  const isPart = entry && (entries[entry].link.to === pathname || tabsOf(entry).some(({ link }) => link.to === pathname))
  const above = entries[!entry || isPart ? 'overview' : entry]
  return (
    <div className="flex h-13 flex-none items-center px-4 md:hidden">
      {pathname === '/' ? (
        <Name />
      ) : (
        <>
          <div ref={lineRef} className="peer min-w-0" />
          <div className="min-w-0 peer-[:not(:empty)]:hidden">
            <Above step={above} />
          </div>
        </>
      )}
    </div>
  )
}

/** Without a place in the history, which would come between a page and the one before it. */
const skip = (event: MouseEvent) => {
  event.preventDefault()
  document.getElementById('content')?.focus()
}

/** Whether somebody writes something, where a key is a character. */
const writes = (target: EventTarget | null) => target instanceof HTMLElement && (target.isContentEditable || target.matches('input, textarea, select'))

/** Opens the search with Ctrl K, or with a slash outside of a field. */
function useShortcut(open: () => void) {
  useEffect(() => {
    const press = (event: KeyboardEvent) => {
      const control = event.ctrlKey || event.metaKey
      if (!(event.key.toLowerCase() === 'k' && control) && !(event.key === '/' && !control && !event.altKey && !writes(event.target))) return
      // It is open already.
      if (document.querySelector('dialog:modal')) return
      event.preventDefault()
      open()
    }
    window.addEventListener('keydown', press)
    return () => window.removeEventListener('keydown', press)
  }, [open])
}

const phoneEntry = 'flex h-14 flex-1 flex-col items-center justify-center gap-1 text-[11px] leading-[14px] font-medium'
const onPhone: EntryName[] = ['overview', 'apps', 'security']

function PhoneButton({ word, icon, current, ...button }: { word: string; icon: IconName; current?: boolean; onClick: () => void; 'aria-expanded'?: boolean; 'aria-controls'?: string; 'aria-haspopup'?: 'dialog'; ref?: Ref<HTMLButtonElement> }) {
  return (
    <button type="button" {...button} className={`${phoneEntry} ${current ? 'text-bone-1' : 'text-bone-3'}`}>
      <Icon name={icon} size={20} />
      {word}
    </button>
  )
}

export function Shell({ session, children }: { session: GetSessionResponse; children: ReactNode }) {
  const { pathname, entry } = useEntry()
  const wide = useWide()
  const markOf = useMarks()
  const [menu, setMenu] = useState(false)
  const [search, setSearch] = useState(false)
  const [line, setLine] = useState<HTMLElement | null>(null)
  const button = useRef<HTMLButtonElement>(null)
  const open = menu && !wide
  const hasPanel = [useShownRun(), useOpenForm()].some((shown) => shown !== undefined)
  const isAway = isRestarting(useActivity())
  // The button of the browser for the page before leads away from the menu too.
  const [at, setAt] = useState(pathname)
  if (at !== pathname) {
    setAt(pathname)
    setMenu(false)
  }
  // A phone has one sheet at a time.
  if (open && hasPanel) setMenu(false)
  const { find, leave } = useMemo(
    () => ({
      find: () => {
        setMenu(false)
        setSearch(true)
      },
      leave: () => setMenu(false),
    }),
    [],
  )
  useShortcut(find)
  return (
    <PhoneLine value={line}>
      <a href="#content" onClick={skip} className="bg-bone-1 text-ground-1 sr-only z-50 rounded-md px-3 py-2 focus:not-sr-only focus:fixed focus:top-2 focus:left-2">
        Skip to the content
      </a>
      <div className="flex min-h-dvh">
        <div className="border-rule-1 sticky top-0 flex h-dvh w-[216px] flex-none flex-col overflow-y-auto border-r px-3 pb-3 max-md:hidden">
          <Name className="mb-2 h-12 flex-none pl-1.5" />
          <Menu session={session} current={entry} />
        </div>
        <div inert={open || (hasPanel && !wide)} className="flex min-w-0 flex-1 flex-col">
          <TopLine pathname={pathname} entry={entry} lineRef={setLine} />
          <header className="bg-ground-1 border-rule-1 sticky top-0 z-20 h-12 flex-none border-b px-10 max-md:hidden">
            <div className="flex h-full max-w-[1120px] items-center justify-between gap-6">
              <button type="button" aria-label="Find or do" aria-haspopup="dialog" aria-keyshortcuts="Control+K /" onClick={find} className="border-edge text-bone-3 hover:bg-ground-2 flex h-8 w-95 items-center gap-2.5 rounded-md border pr-1.5 pl-2.5">
                <Icon name="search" />
                Find or do…
                <kbd className="type-mono-small border-rule-2 ml-auto rounded-sm border px-1.5">Ctrl K</kbd>
              </button>
              {!hasPanel && <ActivityButton />}
            </div>
          </header>
          {/* Nobody hears what a button asks for while Nodekeep restarts. */}
          <main id="content" inert={isAway} tabIndex={-1} className="flex w-full max-w-[1200px] min-w-0 flex-1 flex-col gap-6 px-4 pt-1 pb-36 outline-none md:px-10 md:pt-8 md:pb-16">
            {children}
          </main>
        </div>
        <Panel trial={session.waitingRun?.id} />
      </div>
      {open && (
        <Sheet id="menu" label="Menu" opener={button} onClose={leave}>
          <Menu large session={session} current={entry} onClick={leave} />
        </Sheet>
      )}
      <div className="bg-ground-2 border-rule-1 fixed inset-x-0 bottom-0 z-40 border-t pb-[env(safe-area-inset-bottom)] md:hidden">
        <ActivityLine />
        <nav aria-label="Phone" className="flex">
          {onPhone.map((name) => {
            const { title, icon, link } = entries[name]
            const current = !open && entry === name
            return (
              <Link key={name} {...closed(link)} onClick={leave} activeOptions={{ exact: true, includeSearch: false }} aria-current={current ? 'page' : undefined} className={`${phoneEntry} ${current ? 'text-bone-1' : 'text-bone-3'}`}>
                <span className="relative">
                  <Icon name={icon} size={20} />
                  <WarningMark of={markOf(name)} className="absolute -top-0.5 -right-1.5 size-1.5" />
                </span>
                {title}
              </Link>
            )
          })}
          <PhoneButton word="Search" icon="search" aria-haspopup="dialog" onClick={find} />
          <PhoneButton ref={button} word="Menu" icon="menu" current={open} aria-expanded={open} aria-controls={open ? 'menu' : undefined} onClick={() => setMenu(!menu)} />
        </nav>
      </div>
      <Announcer />
      <Search open={search} onClose={() => setSearch(false)} />
    </PhoneLine>
  )
}
