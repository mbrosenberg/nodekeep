import { Fragment, useEffect, useRef, useState, type ReactNode } from 'react'
import { isAdmin, type AppStatus, type CurrentUser, type LauncherTile } from '../api/client'
import { AccountControls } from '../components/AccountControls'
import { Brand } from '../components/Brand'
import { Icon } from '../components/Icon'
import { Link } from '../components/Link'
import { Dot, Notice } from '../components/ui'
import { useAccount } from '../lib/account'
import { summarizeContainers, summarizeHost, type Status } from '../lib/containers'
import { summarizeGit } from '../lib/git'
import { useLive, type Live } from '../lib/live'
import { summarizeAutomation, summarizeSecurity, useBackups, usePosture, useUpdates } from '../lib/maintenance'
import { useSecretsStatus } from '../lib/secrets'
import { iconColors } from '../lib/tones'
import { useStaleSince } from '../lib/useStaleSince'

// All tiles have the same size, whatever they contain.
const tileClass =
  'relative flex h-[118px] flex-col justify-between rounded-[14px] border border-line bg-linear-to-b from-surface-2 to-surface px-3.5 py-3 ' +
  'transition-colors hover:border-line-strong hover:from-raised lg:h-[156px] lg:rounded-2xl lg:p-[18px]'

function TileBody({ tile, arrow, children }: { tile: LauncherTile; arrow: 'external' | 'chevron'; children: ReactNode }) {
  return (
    <>
      <Icon name={arrow} className="absolute top-3.5 right-3.5 size-4 text-faint lg:top-[18px] lg:right-[18px]" />
      <span className={`grid size-[34px] place-items-center rounded-[10px] lg:size-[42px] lg:rounded-xl ${iconColors(tile.icon)}`}>
        <Icon name={tile.icon ?? 'app'} className="size-[19px] lg:size-[22px]" />
      </span>
      <span className="block min-w-0">
        <b className="block truncate text-[14.5px] font-semibold tracking-[-0.012em] lg:text-base">{tile.name}</b>
        <span className="mt-0.5 flex items-center gap-1.5 text-[11.5px] leading-tight text-muted lg:text-[12.5px]">{children}</span>
      </span>
    </>
  )
}

const problems: Partial<Record<AppStatus, string>> = { stopped: 'Not running', degraded: 'Partly running' }

function ApplicationTile({ tile, status }: { tile: LauncherTile; status: AppStatus }) {
  const problem = problems[status]
  return (
    <a href={tile.url} target="_blank" rel="noreferrer" className={tileClass} title={problem}>
      <TileBody tile={tile} arrow="external">
        {problem && <Dot tone={status === 'stopped' ? 'fail' : 'warn'} />}
        <span className="truncate">{tile.description}</span>
        {problem && <span className="sr-only">({problem})</span>}
      </TileBody>
    </a>
  )
}

function missingStatus(error?: string): Status {
  return error ? { tone: 'warn', label: 'Agent unavailable' } : { tone: 'muted', label: 'Checking…' }
}

function adminStatus(tile: LauncherTile, live: Live, stale: boolean): Status {
  if (tile.plannedMilestone) return { tone: 'muted', label: `Not available yet · ${tile.plannedMilestone}` }
  if (stale) return { tone: 'warn', label: 'No recent data' }
  if (tile.id === 'apps' && live.containers) return summarizeContainers(live.containers)
  if (tile.id === 'host' && live.host) return summarizeHost(live.host.value)
  if (tile.id === 'platform' && live.git) return summarizeGit(live.git)
  const errors: Record<string, string | undefined> = { apps: live.containersError, host: live.hostError, platform: live.gitError }
  return missingStatus(errors[tile.id])
}

/** The event stream does not report on this area, so its tile asks for the state. */
function SecurityTile({ tile }: { tile: LauncherTile }) {
  const { data, error } = useSecretsStatus()
  const posture = usePosture()
  return <AdminTile tile={tile} status={data && !error ? summarizeSecurity(data, posture.error ? undefined : posture.data) : missingStatus(error)} />
}

/** Like SecurityTile. */
function AutomationTile({ tile }: { tile: LauncherTile }) {
  const backups = useBackups()
  const updates = useUpdates()
  const error = backups.error ?? updates.error
  return <AdminTile tile={tile} status={backups.data && updates.data && !error ? summarizeAutomation(backups.data, updates.data) : missingStatus(error)} />
}

const ownTiles: Partial<Record<string, typeof SecurityTile>> = { security: SecurityTile, automation: AutomationTile }

/**
 * Breaks a line between the parts of a summary rather than within the last ones.
 * Tiles on small screens have room for the main part only.
 */
function Summary({ status: { label, main } }: { status: Status }) {
  const parts = label.split(' · ')
  const extra = main !== undefined && parts.includes(main) ? 'max-sm:hidden' : ''
  return (
    <span>
      {parts.map((part, index) => (
        <Fragment key={part}>
          {index > 0 && <span className={extra}>{' · '}</span>}
          <span className={part === main ? 'whitespace-nowrap' : `${index > 0 ? 'whitespace-nowrap' : ''} ${extra}`}>{part}</span>
        </Fragment>
      ))}
    </span>
  )
}

function AdminTile({ tile, status }: { tile: LauncherTile; status: Status }) {
  return (
    <Link href={tile.url} className={tileClass}>
      <TileBody tile={tile} arrow="chevron">
        <Dot tone={status.tone} />
        <Summary status={status} />
      </TileBody>
    </Link>
  )
}

/** With one or two tiles, a section is in the middle of large screens, and no wider than the search above. */
function sectionLayout(size: number): { section: string; grid: string } {
  if (size === 1) return { section: 'lg:mx-auto lg:max-w-[312px]', grid: 'lg:grid-cols-1' }
  if (size === 2) return { section: 'lg:mx-auto lg:max-w-[640px]', grid: 'lg:grid-cols-2' }
  return { section: '', grid: 'lg:grid-cols-5' }
}

/** size is how many tiles there are without a search, so that typing does not move them. */
function Section({ id, title, note, size, children }: { id: string; title: string; note: ReactNode; size: number; children: ReactNode }) {
  const { section, grid } = sectionLayout(size)
  return (
    <section aria-labelledby={id} className={`mb-6 lg:mb-9 ${section}`}>
      <div className="mx-0.5 mb-3 flex items-center justify-between gap-2.5">
        <h2 id={id} className="text-[12.5px] font-semibold tracking-[0.1em] text-muted uppercase">
          {title}
        </h2>
        <span className="inline-flex items-center gap-1.5 text-xs text-faint">{note}</span>
      </div>
      <div className={`grid grid-cols-2 gap-2.5 md:grid-cols-3 lg:gap-4 ${grid}`}>{children}</div>
    </section>
  )
}

function SearchField({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  const input = useRef<HTMLInputElement>(null)

  useEffect(() => {
    const focus = (event: KeyboardEvent) => {
      const typing = event.target instanceof HTMLElement && event.target.closest('input, textarea, select, [contenteditable]')
      if (event.key !== '/' || event.ctrlKey || event.metaKey || event.altKey || typing) return
      event.preventDefault()
      input.current?.focus()
    }
    window.addEventListener('keydown', focus)
    return () => window.removeEventListener('keydown', focus)
  }, [])

  return (
    <label className="mx-auto mb-6 flex h-12 max-w-[640px] items-center gap-3 rounded-xl border border-line-strong bg-surface pr-3 pl-3.5 text-[15px] shadow-[0_12px_32px_rgba(0,0,0,.28)] focus-within:border-mint/60 lg:mb-11 lg:h-[54px] lg:rounded-[14px] lg:pl-[18px]">
      <Icon name="search" className="size-[19px] text-muted" />
      <input
        ref={input}
        type="search"
        aria-label="Search"
        placeholder="Search apps…"
        value={value}
        onChange={(event) => onChange(event.target.value)}
        onKeyDown={(event) => event.key === 'Escape' && onChange('')}
        className="min-w-0 flex-1 bg-transparent placeholder:text-faint focus:outline-none [&::-webkit-search-cancel-button]:hidden"
      />
      <kbd aria-hidden="true" className="hidden rounded-md border border-line-strong bg-raised px-1.5 py-1 font-mono text-[11px] leading-none font-semibold text-muted sm:inline-flex">
        /
      </kbd>
    </label>
  )
}

function signInMethod({ authentication }: CurrentUser): string {
  if (authentication.method === 'demo') return 'Demo mode'
  return authentication.passkey ? 'Signed in with a passkey' : 'Signed in with OIDC'
}

export function Launcher() {
  const { user, launcher, launcherError } = useAccount()
  const live = useLive()
  const stale = useStaleSince() !== null
  const [query, setQuery] = useState('')

  const needle = query.trim().toLowerCase()
  const tilesOf = (id: 'applications' | 'admin') => launcher?.groups.find((group) => group.id === id)?.tiles ?? []
  const visible = (id: 'applications' | 'admin') => {
    return tilesOf(id).filter((tile) => `${tile.name} ${tile.description ?? ''}`.toLowerCase().includes(needle))
  }
  const applications = visible('applications')
  // The server sends no admin tiles to members. Checking the role as well keeps
  // a stale response from showing them.
  const admin = isAdmin(user) ? visible('admin') : []
  const instance = launcher?.instance
  const facts = instance
    ? [instance.hostname ?? instance.baseDomain, instance.os, `Nodekeep ${instance.version}`, signInMethod(user)].filter(Boolean)
    : []

  return (
    <div className="flex min-h-dvh flex-col bg-[radial-gradient(880px_400px_at_50%_-140px,rgba(16,185,129,.11),transparent_70%)]">
      <header className="flex h-14 items-center justify-between gap-3 px-4 lg:h-16 lg:px-8">
        <Brand />
        <AccountControls />
      </header>

      <main className="mx-auto w-full max-w-[1168px] flex-1 px-4 pt-2.5 pb-6 lg:px-6 lg:pt-12">
        <div className="mb-3.5 lg:mb-[22px] lg:text-center">
          <h1 className="text-[23px] leading-tight font-bold tracking-[-0.028em] lg:text-[30px]">Welcome back, {user.displayName}</h1>
          {instance && (
            <p className="mt-1 text-[13px] text-muted lg:mt-[7px] lg:text-sm">
              Everything on <span className="font-mono text-[0.9em]">{instance.baseDomain}</span>, in one place.
            </p>
          )}
        </div>
        <SearchField value={query} onChange={setQuery} />

        {launcherError && <Notice tone="fail">{launcherError}</Notice>}
        {launcher && applications.length + admin.length === 0 && (
          <p className="py-8 text-center text-muted">{needle ? `Nothing matches “${query.trim()}”.` : 'No applications are configured yet.'}</p>
        )}
        {applications.length > 0 && (
          <Section id="applications" title="Applications" note={applications.length === 1 ? '1 app' : `${applications.length} apps`} size={tilesOf('applications').length}>
            {applications.map((tile) => (
              <ApplicationTile key={tile.id} tile={tile} status={live.apps[tile.id] ?? tile.status} />
            ))}
          </Section>
        )}
        {admin.length > 0 && (
          <Section
            id="admin"
            title="Admin"
            size={tilesOf('admin').length}
            note={
              <>
                <Icon name="lock" className="size-[13px]" />
                <span>
                  Only visible to <span className="font-mono text-[0.9em]">{instance?.adminGroup ?? 'administrators'}</span>
                </span>
              </>
            }
          >
            {admin.map((tile) => {
              const OwnTile = tile.plannedMilestone ? undefined : ownTiles[tile.id]
              return OwnTile ? <OwnTile key={tile.id} tile={tile} /> : <AdminTile key={tile.id} tile={tile} status={adminStatus(tile, live, stale)} />
            })}
          </Section>
        )}
      </main>

      <footer className="flex flex-wrap justify-center px-6 pb-5 text-xs text-faint">
        {facts.map((fact, index) => (
          <span key={fact}>
            {index > 0 && (
              <span aria-hidden="true" className="mx-1.5">
                ·
              </span>
            )}
            {fact}
          </span>
        ))}
      </footer>
    </div>
  )
}
