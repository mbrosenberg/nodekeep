import { useEffect, useState } from 'react'
import type { LauncherTile, Stack } from '../api/client'
import { Button, ButtonLink, Empty, ErrorLine, FilterButtons, FilterField, Notice, Pill } from '../components/ui'
import { useAccount } from '../lib/account'
import { applicationOf } from '../lib/containers'
import { matches } from '../lib/filter'
import { stackPath, stackStatus } from '../lib/git'
import { cveSummary, useContainerViews, type ContainerView } from '../lib/inventory'
import { useLive } from '../lib/live'
import { navigate, useSearchParam } from '../lib/router'
import { usePanels, type Panels } from '../lib/panels'
import { scanLabel, useScans, type Scans } from '../lib/scans'
import { useStacks } from '../lib/useStacks'
import { AppIcon } from './AppIcon'
import { ContainerList, ContainerPanels, ContainerRow, ScanStatus } from './containers'
import { Page } from './Page'
import { StackDrawer } from './StackDrawer'

/** One application: a stack of the repository, its containers, or both. */
interface App {
  /** Name of the stack, or of a container without one. */
  key: string
  title: string
  tile?: LauncherTile
  /** Undefined if the repository does not define the application. */
  stack?: Stack
  views: ContainerView[]
}

const filters = [
  { value: 'all', label: 'All' },
  { value: 'updates', label: 'Update available' },
  { value: 'findings', label: 'Open findings' },
  { value: 'drift', label: 'Not in sync' },
] as const

type Filter = (typeof filters)[number]['value']

function inFilter(app: App, filter: Filter): boolean {
  switch (filter) {
    case 'all':
      return true
    case 'updates':
      return app.views.some(({ update }) => update?.update_available)
    case 'findings':
      return app.views.some(({ image, findings }) => cveSummary(image, findings).open > 0)
    case 'drift':
      return app.stack !== undefined && app.stack.drift !== null && app.stack.drift !== 'in_sync'
  }
}

/** The host of an address, which is what users know an application by. */
function domain(url: string): string | undefined {
  try {
    return new URL(url).host
  } catch {
    return undefined
  }
}

interface CardProps {
  app: App
  /** Whether the stacks of the repository are known. Only then is it a fact that an application is not among them. */
  compared: boolean
  scans: Scans
  panels: Panels
  onReview: () => void
}

function AppCard({ app, compared, scans, panels, onReview }: CardProps) {
  const { title, tile, stack, views } = app
  const place = (tile && domain(tile.url)) ?? stack?.path ?? (compared ? 'Not in the configuration repository' : undefined)
  const scanKey = `stack:${app.key}`
  const drift = stack && stack.drift !== 'in_sync' ? stackStatus(stack) : undefined
  const pending = stack?.drift === 'drifted' || stack?.drift === 'missing'
  return (
    <section aria-label={title} className="min-w-0 rounded-xl border border-line bg-surface">
      <header className="flex flex-wrap items-center gap-x-3.5 gap-y-3 px-4 py-4 lg:px-5">
        <AppIcon tile={tile} />
        <div className="min-w-0 flex-1 basis-44">
          <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
            <h2 className="truncate text-[15.5px] font-semibold tracking-[-0.015em]">{title}</h2>
            {drift && <Pill tone={drift.tone}>{drift.label}</Pill>}
          </div>
          {place && <p className="truncate font-mono text-[12px] text-muted">{place}</p>}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {stack && (
            <Button kind={pending ? 'primary' : 'secondary'} aria-label={`${pending ? 'Review and apply' : 'Review'} ${title}`} onClick={onReview}>
              {pending ? 'Review & apply' : 'Review'}
            </Button>
          )}
          {stack && views.length > 0 && (
            <Button icon="scan" aria-label={`Scan ${title}`} disabled={scans.busy} onClick={() => void scans.start(scanKey, { stack: stack.name })}>
              {scanLabel(scans, scanKey, 'Scan')}
            </Button>
          )}
          {tile && (
            <ButtonLink href={tile.url} target="_blank" rel="noopener noreferrer" icon="external" aria-label={`Open ${title} (opens in a new tab)`}>
              Open
            </ButtonLink>
          )}
        </div>
      </header>
      {stack?.message && <p className="px-4 pb-3.5 text-[12.5px] text-rose [overflow-wrap:anywhere] lg:px-5">{stack.message}</p>}
      <ScanStatus scans={scans} id={scanKey} name={title} className="px-4 pb-4 lg:px-5" />
      {views.length > 0 ? (
        <div className="border-t border-line/70">
          <ContainerList label={`Containers of ${title}`}>
            {views.map((view) => (
              <ContainerRow key={view.container.id} view={view} scans={scans} panels={panels} />
            ))}
          </ContainerList>
        </div>
      ) : (
        <p className="border-t border-line/70 px-4 py-3.5 text-[12.5px] text-faint lg:px-5">
          {stack?.drift === null ? 'The state of its containers is unknown.' : 'It has no containers on this host. Review and apply the stack to create them.'}
        </p>
      )}
    </section>
  )
}

/**
 * The applications of this server, each with its containers and what can be
 * done about them. The address names the stack whose review is open, and the
 * container whose vulnerabilities are listed, so that others can link to them.
 */
export function AppsPage() {
  const { launcher } = useAccount()
  const { git, gitError, containers: list, containersError } = useLive()
  const configured = git !== undefined && git.sync_state !== 'not_configured'
  const stacks = useStacks()
  const { views } = useContainerViews('app')
  const scans = useScans()
  const panels = usePanels()
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState<Filter>('all')
  const [requested, setSelected] = useSearchParam('stack')

  const all = configured ? (stacks.data?.stacks ?? []) : []
  const defined = all.filter((stack) => stack.scope === 'app')
  const keys = [...new Set([...defined.map((stack) => stack.name), ...views.map(({ container }) => container.stack || container.name)])]
  const apps: App[] = keys
    .map((key) => {
      const tile = applicationOf(key, launcher)
      return { key, title: tile?.name ?? key, tile, stack: defined.find((stack) => stack.name === key), views: views.filter(({ container }) => (container.stack || container.name) === key) }
    })
    .sort((a, b) => a.title.localeCompare(b.title))

  // Anybody can write a link. Only a name from the repository opens something.
  const selected = defined.find((stack) => stack.name === requested)
  const elsewhere = all.find((stack) => stack.name === requested && stack.scope === 'platform')
  useEffect(() => {
    // The stacks of the platform are reviewed next to its containers.
    if (elsewhere) navigate(stackPath(elsewhere.name, 'platform'), { replace: true })
  }, [elsewhere])

  const needle = query.trim().toLowerCase()
  const shown = apps.filter(
    (app) => inFilter(app, filter) && matches(needle, [app.key, app.title, ...(app.stack?.images ?? []), ...app.views.flatMap(({ container }) => [container.name, container.image])]),
  )
  const loading = !list && !containersError
  return (
    <Page title="Apps" actions={<FilterField placeholder="Filter apps, containers, and images…" value={query} onChange={setQuery} />}>
      {panels.stepUpFailed && <Notice tone="fail">Your identity was not confirmed, so nothing was changed.</Notice>}
      {gitError && <Notice tone="fail">{gitError}</Notice>}
      {git?.sync_state === 'not_configured' && (
        <Notice tone="warn">No configuration repository is set up. Start nodekeep-agent with --config-repo to compare and apply stacks.</Notice>
      )}
      {containersError && <Notice tone="fail">{containersError}</Notice>}
      {list && !list.docker_available && <Notice tone="warn">The host agent cannot reach Docker, so the state of the containers is unknown.</Notice>}
      {configured && stacks.error && <ErrorLine>{stacks.error}</ErrorLine>}
      {configured && stacks.data && requested !== undefined && !selected && !elsewhere && (
        <ErrorLine>The repository contains no stack with the name “{requested}”.</ErrorLine>
      )}
      {apps.length > 0 && (
        <div className="mb-4">
          <FilterButtons
            label="Filter apps"
            options={filters.map((option) => ({ ...option, count: apps.filter((app) => inFilter(app, option.value)).length }))}
            value={filter}
            onChange={setFilter}
          />
        </div>
      )}
      {loading && <Empty>Loading apps…</Empty>}
      {!loading && shown.length === 0 && <Empty>{apps.length === 0 ? 'No apps run on this host yet.' : 'Nothing matches the filter.'}</Empty>}
      <div className="flex min-w-0 flex-col gap-3.5">
        {shown.map((app) => (
          <AppCard key={app.key} app={app} compared={configured && stacks.data !== undefined} scans={scans} panels={panels} onReview={() => setSelected(app.key)} />
        ))}
      </div>
      {selected && <StackDrawer name={selected.name} title={applicationOf(selected.name, launcher)?.name ?? selected.name} onClose={() => setSelected(undefined)} />}
      <ContainerPanels panels={panels} views={views} scans={scans} />
    </Page>
  )
}
