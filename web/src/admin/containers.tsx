import { useState, type ReactNode } from 'react'
import type { ImageUpdate } from '../api/client'
import { Icon } from '../components/Icon'
import { Button, Disclosure, ErrorLine, LiveDot, Pill, Progress, Version } from '../components/ui'
import { containerStatus } from '../lib/containers'
import { ago } from '../lib/format'
import { checkName, cveSummary, hardeningSummary, imageTag, roleName, sortedFacts, updatableTag, type ContainerView } from '../lib/inventory'
import type { Panels } from '../lib/panels'
import { scanLabel, type Scans } from '../lib/scans'
import type { Tone } from '../lib/tones'
import { useRun } from '../lib/useRun'
import { ContainerDrawer } from './ContainerDrawer'
import { CveDrawer } from './CveDrawer'
import { ImageUpdateDrawer } from './ImageUpdateDrawer'
import { Elapsed, QueuedPill, RunLog } from './RunView'

const badgeColors: Record<Tone, string> = {
  ok: 'border-emerald/30 bg-emerald/8 text-mint hover:bg-emerald/15',
  info: 'border-line-strong bg-raised/60 text-slate-200 hover:bg-raised',
  warn: 'border-amber/35 bg-amber/8 text-gold hover:bg-amber/15',
  fail: 'border-red/40 bg-red/10 text-rose hover:bg-red/18',
  muted: 'border-line bg-raised/40 text-muted hover:text-ink',
}

/** The vulnerabilities of an image in a few words. It opens the list of them. */
export function CveBadge({ view, onOpen }: { view: Pick<ContainerView, 'container' | 'image' | 'findings'>; onOpen: () => void }) {
  const summary = cveSummary(view.image, view.findings)
  return (
    <button
      type="button"
      aria-haspopup="dialog"
      aria-label={`View CVEs of ${view.container.name}: ${summary.label}`}
      onClick={onOpen}
      className={`inline-flex h-7 touch-target max-w-full items-center gap-1.5 rounded-full border pr-2.5 pl-2 text-[12px] font-medium whitespace-nowrap transition-colors ${badgeColors[summary.tone]}`}
    >
      <Icon name={summary.scanned && summary.open === 0 ? 'security' : 'shield'} className="size-[13px]" />
      <span className="truncate">{summary.label}</span>
    </button>
  )
}

/** When an image was last scanned. */
export function Scanned({ at, failed = false }: { at: string | null | undefined; failed?: boolean }) {
  if (!at) return <span className="text-[12px] text-faint">Never scanned</span>
  return (
    <span className="text-[12px] whitespace-nowrap text-faint">
      Scanned <time dateTime={at}>{ago(at)}</time>
      {failed && <span className="text-gold"> · last attempt failed</span>}
    </span>
  )
}

/** The tag in use, and the newer one if the registry has it. */
export function ImageState({ image, update }: { image: string; update?: ImageUpdate }) {
  const tag = update?.current_tag || imageTag(image) || 'digest'
  if (update?.update_available && update.available_tag) return <Version from={tag} to={update.available_tag} />
  return (
    <span className="inline-flex min-w-0 items-center gap-1.5 text-[12.5px] whitespace-nowrap text-muted" title={update?.status === 'failed' ? update.message : undefined}>
      <span className="truncate font-mono text-[12px] font-medium text-slate-200">{tag}</span>
      {update?.status === 'current' && <span className="text-faint">· up to date</span>}
      {update?.status === 'pinned' && <span className="text-faint">· pinned</span>}
    </span>
  )
}

function ScanRun({ id, name }: { id: string; name: string }) {
  const { run, error } = useRun(id)
  const [log, setLog] = useState(false)
  if (!run) return error ? <ErrorLine>{error}</ErrorLine> : null
  const running = run.status === 'running'
  return (
    <>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        {running ? (
          <span className="inline-flex items-center gap-2 text-[12.5px] font-medium text-mint">
            <LiveDot />
            Scanning…
          </span>
        ) : run.status === 'succeeded' ? (
          <Pill tone="ok" icon="check">
            Done
          </Pill>
        ) : (
          <Pill tone="fail" icon="failed">
            Failed
          </Pill>
        )}
        <span className={`min-w-0 flex-1 basis-32 text-[12.5px] [overflow-wrap:anywhere] ${run.status === 'failed' ? 'text-rose' : 'text-muted'}`}>
          {running ? `Trivy is scanning the image of ${name}` : run.summary || (run.status === 'succeeded' ? 'The findings are up to date.' : 'The scan did not finish.')}
        </span>
        <Elapsed run={run} />
        <button type="button" aria-expanded={log} onClick={() => setLog(!log)} className="touch-target rounded-md px-1 text-[12.5px] font-medium text-muted hover:text-ink">
          {log ? 'Hide log' : 'Show log'}
        </button>
      </div>
      {running && (
        <div className="mt-2.5">
          <Progress label={`Scan of ${name} in progress`} />
        </div>
      )}
      {log && (
        <div className="mt-2.5">
          <RunLog run={run} height="h-40" />
        </div>
      )}
    </>
  )
}

/**
 * What a scan that was started for a key is doing, next to what it scans:
 * queued, scanning with a clock, then done or failed. Nothing if none was
 * started, so className is the room around it, which is only there with it.
 */
export function ScanStatus({ scans, id, name, className }: { scans: Scans; id: string; name: string; className: string }) {
  const phase = scans.phase(id)
  const runId = scans.runId(id)
  if (phase === 'idle') return null
  const frame = { queued: 'border-amber/30', scanning: 'border-emerald/30', done: 'border-line', failed: 'border-red/35' }[phase]
  return (
    <div className={className}>
      <div role="status" aria-label={`Scan of ${name}`} data-phase={phase} className={`rounded-lg border bg-rail/60 px-3 py-2.5 transition-colors duration-300 motion-safe:animate-rise ${frame}`}>
        {runId ? (
          <ScanRun key={runId} id={runId} name={name} />
        ) : phase === 'queued' ? (
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
            <QueuedPill />
            <span className="text-[12.5px] text-muted">Waiting for the host to accept the scan…</span>
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
            <Pill tone="fail" icon="failed">
              Failed
            </Pill>
            <span className="text-[12.5px] text-rose">{scans.failure(id)}</span>
          </div>
        )}
      </div>
    </div>
  )
}

/**
 * How a container is confined, behind one line. Checks that do not pass because
 * the role of the stack requires it are marked as expected, not as failures.
 */
export function Hardening({ view }: { view: ContainerView }) {
  const { hardening } = view
  if (!hardening || hardening.facts.length === 0) return null
  const summary = hardeningSummary(hardening)
  return (
    <Disclosure plain title="Runtime hardening" summary={summary.label} tone={summary.tone}>
      <ul aria-label={`Hardening checks of ${hardening.container_name}`} className="grid gap-x-6 px-4 py-2 sm:grid-cols-2 lg:px-5">
        {sortedFacts(hardening.facts).map((fact) => (
          <li key={fact.check} className="flex items-start gap-2.5 py-1.5 text-[12.5px]">
            <Icon
              name={fact.passed ? 'check' : fact.expected ? 'shield' : 'alert'}
              className={`mt-px size-[15px] ${fact.passed ? 'text-mint' : fact.expected ? 'text-sky' : 'text-amber'}`}
            />
            <span className="min-w-0">
              <span className={fact.passed ? 'text-muted' : 'font-medium'}>{checkName(fact.check)}</span>
              {!fact.passed && (
                <span className={`ml-1.5 text-[11.5px] font-medium ${fact.expected ? 'text-sky' : 'text-gold'}`}>
                  {fact.expected ? `Expected for the ${roleName(hardening.role).toLowerCase()}` : 'Needs attention'}
                </span>
              )}
              {fact.reason && <span className="block text-faint [overflow-wrap:anywhere]">{fact.reason}</span>}
            </span>
          </li>
        ))}
      </ul>
    </Disclosure>
  )
}

/** The panel that is open, if it belongs to one of these containers. */
export function ContainerPanels({ panels, views, scans }: { panels: Panels; views: ContainerView[]; scans: Scans }) {
  // Anybody can write a link. Only the name of a container opens something.
  const find = (name: string | undefined) => views.find((view) => view.container.name === name)
  const listed = find(panels.cves)
  const other = find(panels.panel?.name)
  if (listed) return <CveDrawer view={listed} scans={scans} onUpdate={() => panels.openUpdate(listed.container.name)} onClose={panels.close} />
  if (other && panels.panel?.kind === 'update' && other.update) return <ImageUpdateDrawer update={other.update} onClose={panels.close} />
  if (other && panels.panel?.kind === 'logs') return <ContainerDrawer container={other.container} restart={panels.restart} onClose={panels.close} />
  return null
}

/** A list of containers. On wide screens, the rows share their columns, so that the same facts are below each other. */
export function ContainerList({ label, children }: { label: string; children: ReactNode }) {
  return (
    <ul aria-label={label} className="xl:grid xl:grid-cols-[minmax(0,1.1fr)_minmax(0,0.6fr)_minmax(0,1.15fr)_auto] xl:gap-x-5">
      {children}
    </ul>
  )
}

interface RowProps {
  view: ContainerView
  scans: Scans
  panels: Panels
  /** A name that says more than that of the container, such as the name of the service. */
  title?: string
  /** What stands under the name, instead of the image. */
  detail?: ReactNode
  /** More actions, such as a link to the web interface of the service. */
  extra?: ReactNode
}

/**
 * One container with everything that can be done about it: its image and the
 * update of it, its vulnerabilities, a scan, its logs, and how it is confined.
 */
export function ContainerRow({ view, scans, panels, title, detail, extra }: RowProps) {
  const { container, image, update } = view
  const { name } = container
  const status = containerStatus(container)
  const newer = updatableTag(update)
  return (
    <li aria-label={name} className="border-b border-line/70 last:border-b-0 xl:col-span-full xl:grid xl:grid-cols-subgrid">
      <div className="grid items-center gap-y-3 px-4 py-4 lg:px-5 xl:col-span-full xl:grid-cols-subgrid">
        <div className="min-w-0">
          <div className="flex min-w-0 items-center gap-2">
            <b className={`truncate font-semibold ${title ? 'text-[14px] tracking-[-0.01em]' : 'font-mono text-[13px]'}`} title={name}>
              {title ?? name}
            </b>
            {status.tone !== 'ok' && <Pill tone={status.tone}>{status.label}</Pill>}
          </div>
          <span className="block truncate text-[12px] text-faint" title={container.image}>
            {detail ?? container.image}
          </span>
        </div>
        <div className="flex min-w-0 items-center">
          <ImageState image={container.image} update={update} />
        </div>
        <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
          <CveBadge view={view} onOpen={() => panels.openCves(name)} />
          <Scanned at={image?.last_scanned_at} failed={image?.failed} />
        </div>
        <div className="flex flex-wrap items-center gap-2 xl:justify-end">
          {newer && (
            <Button kind="mint" icon="update" aria-label={`Update image of ${name} to ${newer}`} onClick={() => panels.openUpdate(name)}>
              Update
            </Button>
          )}
          <Button icon="scan" aria-label={`Scan image of ${name}`} disabled={scans.busy} onClick={() => void scans.start(name, { container: name })}>
            {scanLabel(scans, name, 'Scan image')}
          </Button>
          <Button icon="logs" aria-label={`Logs of ${name}`} onClick={() => panels.openLogs(name)}>
            Logs
          </Button>
          {extra}
        </div>
      </div>
      <ScanStatus scans={scans} id={name} name={name} className="px-4 pb-3.5 lg:px-5 xl:col-span-full" />
      <div className="border-t border-line/50 empty:hidden xl:col-span-full">
        <Hardening view={view} />
      </div>
    </li>
  )
}
