import { useEffect, useState, type ComponentType } from 'react'
import { AccountControls } from '../components/AccountControls'
import { Brand } from '../components/Brand'
import { Icon } from '../components/Icon'
import { Link } from '../components/Link'
import { Bar, Dot, iconButton, Notice } from '../components/ui'
import { useAccount } from '../lib/account'
import { mib, percent, timeOfDay, uptime } from '../lib/format'
import { useLive, type Connection } from '../lib/live'
import { navigate } from '../lib/router'
import type { Tone } from '../lib/tones'
import { useStaleSince } from '../lib/useStaleSince'
import { ActivityPage } from './ActivityPage'
import { AppsPage } from './AppsPage'
import { activity, areas, type Area, type AreaPath } from './areas'
import { AutomationPage } from './AutomationPage'
import { HostPage } from './HostPage'
import { PlatformPage } from './PlatformPage'
import { SecurityPage } from './SecurityPage'

const pages: Record<AreaPath, ComponentType<{ query: string }>> = {
  '/admin/apps': AppsPage,
  '/admin/host': HostPage,
  '/admin/security': SecurityPage,
  '/admin/automation': AutomationPage,
  '/admin/platform': PlatformPage,
  '/admin/activity': ActivityPage,
}

function NavLink({ area, active }: { area: Pick<Area, 'name' | 'icon'> & { path: string }; active: boolean }) {
  return (
    <Link
      href={area.path}
      aria-current={active ? 'page' : undefined}
      className={`flex h-9 items-center gap-2.5 rounded-[9px] px-2.5 text-[13.5px] font-medium ${
        active ? 'bg-raised text-ink ring-1 ring-line-strong ring-inset' : 'text-muted hover:text-ink'
      }`}
    >
      <Icon name={area.icon} className={`size-[18px] ${active ? 'text-mint' : ''}`} />
      {area.name}
    </Link>
  )
}

function StaleNotice() {
  const staleSince = useStaleSince()
  if (staleSince === null) return null
  return <Notice tone="warn">The host stopped reporting. This page shows its state at {timeOfDay(staleSince)}.</Notice>
}

function HostSummary() {
  const { host, hostError } = useLive()
  const stale = useStaleSince() !== null
  if (!host) {
    return (
      <div className="mt-auto rounded-xl border border-line bg-surface p-3 text-xs text-faint">{hostError ?? 'Waiting for the host…'}</div>
    )
  }
  const { hostname, uptime_seconds: seconds, memory } = host.value
  const used = percent(memory.used_bytes, memory.total_bytes)
  return (
    <div className="mt-auto rounded-xl border border-line bg-surface p-3">
      <div className="flex items-center gap-[7px]">
        <Dot tone={stale ? 'warn' : 'ok'} />
        <b className="min-w-0 truncate font-mono text-xs font-semibold" title={hostname}>
          {hostname}
        </b>
      </div>
      <div className="mt-2 mb-1.5">
        <Bar percent={used} label="Memory in use" />
      </div>
      <div className="text-[11.5px] text-faint">
        RAM {mib(memory.used_bytes)} / {mib(memory.total_bytes)} MiB
      </div>
      <div className="text-[11.5px] text-faint">Up {uptime(seconds)}</div>
    </div>
  )
}

const connections: Record<Connection, { tone: Tone; label: string; detail: string }> = {
  live: { tone: 'ok', label: 'Live', detail: 'Updates arrive as they happen' },
  connecting: { tone: 'warn', label: 'Connecting', detail: 'Waiting for the event stream' },
  offline: { tone: 'fail', label: 'Offline', detail: 'The event stream is unavailable' },
}

function ConnectionPill() {
  const { tone, label, detail } = connections[useLive().connection]
  return (
    <span
      role="status"
      title={detail}
      className="inline-flex h-[30px] items-center gap-[7px] rounded-[9px] border border-line px-2.5 text-[12.5px] font-medium whitespace-nowrap text-muted"
    >
      <Dot tone={tone} />
      {label}
    </span>
  )
}

function FilterField({ placeholder, value, onChange }: { placeholder: string; value: string; onChange: (value: string) => void }) {
  return (
    <label className="flex h-9 touch-target w-full max-w-[500px] items-center gap-2.5 rounded-[10px] border border-line-strong bg-surface px-3 text-[13px] focus-within:border-mint/60">
      <Icon name="search" className="size-4 text-faint" />
      <input
        type="search"
        aria-label="Filter"
        placeholder={placeholder}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        onKeyDown={(event) => event.key === 'Escape' && onChange('')}
        className="min-w-0 flex-1 bg-transparent placeholder:text-faint focus:outline-none"
      />
    </label>
  )
}

export default function AdminShell({ path }: { path: string }) {
  const { user } = useAccount()
  const area = [...areas, activity].find((candidate) => candidate.path === path)
  // The filter belongs to one page.
  const [filter, setFilter] = useState({ path, text: '' })
  const [searching, setSearching] = useState(false)
  const query = filter.path === path ? filter.text : ''

  useEffect(() => {
    // /admin itself and unknown areas lead to the first area.
    if (!area) navigate('/admin/apps', { replace: true })
  }, [area])
  if (!area) return null

  const Page = pages[area.path]
  const field = area.filter && <FilterField placeholder={area.filter} value={query} onChange={(text) => setFilter({ path, text })} />
  return (
    <div className="min-h-dvh lg:grid lg:grid-cols-[216px_minmax(0,1fr)]">
      <aside className="sticky top-0 hidden h-dvh flex-col self-start border-r border-line bg-rail px-3 py-3.5 lg:flex">
        <div className="mb-3 px-1.5">
          <Brand />
        </div>
        <h2 className="section-label px-2.5 pt-3.5 pb-1.5">Admin</h2>
        <nav aria-label="Admin areas" className="flex flex-col gap-0.5">
          {areas.map((item) => (
            <NavLink key={item.path} area={item} active={item === area} />
          ))}
        </nav>
        <h2 className="section-label px-2.5 pt-3.5 pb-1.5">Everywhere</h2>
        <nav aria-label="Everywhere" className="flex flex-col gap-0.5">
          <NavLink area={activity} active={area === activity} />
          <NavLink area={{ path: '/', name: 'Launcher', icon: 'home' }} active={false} />
        </nav>
        <HostSummary />
      </aside>

      <div className="flex min-w-0 flex-col">
        <header className="sticky top-0 z-20 border-b border-line bg-canvas/88 backdrop-blur-[10px]">
          <div className="flex h-[52px] items-center justify-between gap-2.5 px-3.5 lg:h-14 lg:gap-4 lg:px-6">
            <div className="lg:hidden">
              {/* The role switcher of the demo needs the space of the name. */}
              <Brand short={user.authentication.method === 'demo'} />
            </div>
            <div className="hidden items-center gap-1.5 text-[13.5px] whitespace-nowrap lg:flex">
              <span className="text-faint">Admin</span>
              <Icon name="chevron" className="size-3.5 text-faint" />
              <b className="font-semibold">{area.name}</b>
            </div>
            <div className="hidden min-w-0 flex-1 justify-center lg:flex">{field}</div>
            <div className="flex min-w-0 items-center gap-1.5 lg:gap-2">
              <div className="hidden lg:block">
                <ConnectionPill />
              </div>
              <Link
                href={activity.path}
                aria-label={activity.name}
                aria-current={area === activity ? 'page' : undefined}
                className={`${iconButton} lg:hidden ${area === activity ? 'border-mint/45 bg-emerald/10 text-mint' : 'border-line text-muted'}`}
              >
                <Icon name={activity.icon} className="size-4" />
              </Link>
              {field && (
                <button
                  type="button"
                  aria-label="Filter"
                  aria-expanded={searching}
                  onClick={() => setSearching(!searching)}
                  className={`${iconButton} lg:hidden ${searching ? 'border-line-strong bg-raised text-ink' : 'border-line text-muted'}`}
                >
                  <Icon name="search" className="size-[15px]" />
                </button>
              )}
              <AccountControls compact />
            </div>
          </div>
          {searching && field && <div className="px-3.5 pb-2.5 lg:hidden">{field}</div>}
        </header>

        <main className="min-w-0 px-3.5 pt-4 pb-24 lg:px-6 lg:pt-[22px] lg:pb-12">
          <StaleNotice />
          <Page query={query.trim().toLowerCase()} />
        </main>
      </div>

      <nav
        aria-label="Admin areas"
        className="fixed inset-x-0 bottom-0 z-30 grid grid-cols-5 border-t border-line bg-rail/95 px-1.5 pt-1.5 pb-[calc(8px+env(safe-area-inset-bottom))] backdrop-blur-md lg:hidden"
      >
        {areas.map((item) => (
          <Link
            key={item.path}
            href={item.path}
            aria-current={item === area ? 'page' : undefined}
            className={`flex min-w-0 flex-col items-center gap-1 rounded-[10px] pt-[7px] pb-[5px] text-[10.5px] font-semibold ${
              item === area ? 'bg-emerald/10 text-mint' : 'text-faint'
            }`}
          >
            <Icon name={item.icon} className="size-[21px]" />
            {item.name}
          </Link>
        ))}
      </nav>
    </div>
  )
}
