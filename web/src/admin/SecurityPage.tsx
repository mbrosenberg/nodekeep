import { useState } from 'react'
import type { ScannedImage, SecurityPosture, Severity, Vulnerability, Waiver } from '../api/client'
import { Cell, Row, Table, type Column } from '../components/Table'
import { Tabs } from '../components/Tabs'
import { Badge, Button, Disclosure, Empty, ErrorLine, FilterButtons, FilterField, Notice, Pill } from '../components/ui'
import { useAccount } from '../lib/account'
import { applicationOf, platformStack } from '../lib/containers'
import { matches } from '../lib/filter'
import { ago, count } from '../lib/format'
import {
  cveSummary,
  findingsByTarget,
  findingState,
  shortImage,
  totalFindings,
  updatableTag,
  useContainerViews,
  waiverExpiry,
  type ContainerView,
  type FindingState,
} from '../lib/inventory'
import { rankedSeverities, severities, toolState } from '../lib/maintenance'
import { useSearchParam } from '../lib/router'
import { scanLabel, useScans, type Scans } from '../lib/scans'
import type { Tone } from '../lib/tones'
import { usePanels, type Panels } from '../lib/panels'
import { CveBadge, ContainerPanels, Scanned, ScanStatus } from './containers'
import { SeverityPill, StatePill, Versions } from './findings'
import { HostUpdatesCard } from './HostUpdates'
import { Page, Section } from './Page'
import { RunProgress, RunQueued } from './RunView'

/** The key of the scan of everything, among those of single containers and stacks. */
const EVERYTHING = '*'

/** Findings of one target that are visible before anybody asks for the rest. */
const PREVIEW = 5

const scopes = [
  { value: 'all', label: 'All' },
  { value: 'host', label: 'Host (OS)' },
  { value: 'platform', label: 'Platform' },
  { value: 'app', label: 'Apps' },
] as const

type Scope = (typeof scopes)[number]['value']

function inScope(item: { scope: Vulnerability['scope'] }, scope: Scope): boolean {
  return scope === 'all' || item.scope === scope
}

const kpis: { value: FindingState; label: string; hint: string; color: string }[] = [
  { value: 'fixable', label: 'Fixable', hint: 'A fixed version exists', color: 'text-mint' },
  { value: 'unfixable', label: 'Unfixable', hint: 'No fixed version yet', color: 'text-gold' },
  { value: 'waived', label: 'Waived', hint: 'Accepted in waivers.yaml', color: 'text-sky' },
]

/** How many findings can be fixed, cannot yet, and are accepted. Each is a filter, and selecting it again removes it. */
function Kpis({ findings, selected, onSelect }: { findings: Vulnerability[]; selected?: FindingState; onSelect: (state: FindingState | undefined) => void }) {
  return (
    <div role="group" aria-label="Findings by fix" className="grid grid-cols-3 gap-2.5 lg:gap-3.5">
      {kpis.map(({ value, label, hint, color }) => {
        const number = findings.filter((finding) => findingState(finding) === value).length
        const pressed = value === selected
        return (
          <button
            key={value}
            type="button"
            aria-pressed={pressed}
            aria-label={`${label}: ${number}`}
            onClick={() => onSelect(pressed ? undefined : value)}
            className={`flex min-h-[76px] min-w-0 flex-col justify-center rounded-xl border px-3.5 py-3 text-left transition-colors lg:px-5 lg:py-4 ${
              pressed ? 'border-emerald/50 bg-raised ring-1 ring-emerald/40' : 'border-line bg-surface hover:border-line-strong'
            }`}
          >
            <span className={`text-[26px] leading-none font-semibold tracking-[-0.03em] lg:text-[30px] ${number > 0 ? color : 'text-faint'}`}>{number}</span>
            <span className="mt-1.5 truncate text-[13px] font-medium">{label}</span>
            <span className="hidden truncate text-[12px] text-faint sm:block">{hint}</span>
          </button>
        )
      })}
    </div>
  )
}

const columns: Column[] = [
  { title: 'CVE', width: 'w-[30%]' },
  { title: 'Severity', width: 'w-[11%]' },
  { title: 'Package', width: 'w-[15%]' },
  { title: 'Installed → fixed', width: 'w-[21%]' },
  { title: 'Status', right: true },
]

function FindingRow({ finding }: { finding: Vulnerability }) {
  const { waiver } = finding
  return (
    <Row>
      <Cell label="CVE" place="title">
        <b className="block font-mono text-[12.5px] font-semibold [overflow-wrap:anywhere]">{finding.id}</b>
        <span className="block text-[12px] text-faint lg:truncate" title={finding.title}>
          {finding.title}
        </span>
        {waiver && (
          <span className={`mt-1 block text-[12px] [overflow-wrap:anywhere] ${waiver.expired ? 'text-gold' : 'text-muted'}`}>
            {waiver.expired ? 'Waiver expired' : 'Waived'} · {waiverExpiry(waiver)} · {waiver.reason}
          </span>
        )}
      </Cell>
      <Cell label="Severity">
        <SeverityPill severity={finding.severity} />
      </Cell>
      <Cell label="Package">
        <span className="font-mono text-xs [overflow-wrap:anywhere]">{finding.package}</span>
      </Cell>
      <Cell label="Installed → fixed" place="wide">
        <Versions finding={finding} />
      </Cell>
      <Cell label="Status" place="status">
        <div className="lg:text-right">
          <StatePill finding={finding} />
        </div>
      </Cell>
    </Row>
  )
}

/** One target of the scans with what is known about it. */
interface Target {
  image: ScannedImage
  /** Its findings that fit the filters. */
  shown: Vulnerability[]
  /** All of its listed findings. */
  findings: Vulnerability[]
  /** A container that runs the image. Undefined for the host, and for an image that no container runs any more. */
  view?: ContainerView
  title: string
  scopeLabel: string
}

function scanKey(image: ScannedImage): string {
  return `image:${image.image}`
}

function TargetHeader({ target, scans, panels }: { target: Target; scans: Scans; panels: Panels }) {
  const { image, view, title, scopeLabel } = target
  const host = image.scope === 'host'
  const summary = cveSummary(image, target.findings)
  const newer = updatableTag(view?.update)
  return (
    <header className="flex flex-wrap items-center gap-x-3 gap-y-3 px-4 py-4 lg:px-5">
      <div className="min-w-0 flex-1 basis-56">
        <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1.5">
          <h3 className="truncate text-[14.5px] font-semibold tracking-[-0.01em]">{title}</h3>
          <Pill tone="muted">{scopeLabel}</Pill>
        </div>
        <p className="mt-0.5 flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-0.5">
          {!host && (
            <span className="truncate font-mono text-[12px] text-muted" title={image.image}>
              {shortImage(image.image)}
            </span>
          )}
          <Scanned at={image.last_scanned_at} failed={image.failed} />
        </p>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        {view ? <CveBadge view={view} onOpen={() => panels.openCves(view.container.name)} /> : <Pill tone={summary.tone}>{summary.label}</Pill>}
        {view && newer && (
          <Button kind="mint" icon="update" aria-label={`Update image of ${view.container.name} to ${newer}`} onClick={() => panels.openUpdate(view.container.name)}>
            Update image
          </Button>
        )}
        {!host && (
          <Button icon="scan" aria-label={`Scan ${title}`} disabled={scans.busy} onClick={() => void scans.start(scanKey(image), { image: image.image })}>
            {scanLabel(scans, scanKey(image), 'Scan')}
          </Button>
        )}
      </div>
    </header>
  )
}

function TargetCard({ target, scans, panels }: { target: Target; scans: Scans; panels: Panels }) {
  const [all, setAll] = useState(false)
  const { image, shown, title } = target
  return (
    <section aria-label={title} className="min-w-0 rounded-xl border border-line bg-surface">
      <TargetHeader target={target} scans={scans} panels={panels} />
      <ScanStatus scans={scans} id={scanKey(image)} name={title} className="px-4 pb-4 lg:px-5" />
      {image.scope === 'host' && (
        <p className="px-4 pb-3.5 text-[12.5px] text-faint lg:px-5">The packages of the host are scanned with everything else, and patched with the host OS updates.</p>
      )}
      <div className="border-t border-line/70">
        <Table label={`Vulnerabilities of ${title}`} columns={columns}>
          {shown.slice(0, all ? undefined : PREVIEW).map((finding, index) => (
            <FindingRow key={`${index} ${finding.id} ${finding.package}`} finding={finding} />
          ))}
        </Table>
      </div>
      {shown.length > PREVIEW && (
        <div className="border-t border-line/70 p-2.5 text-center">
          <Button kind="ghost" aria-expanded={all} onClick={() => setAll(!all)}>
            {all ? 'Show fewer' : `Show all ${shown.length}`}
          </Button>
        </div>
      )}
    </section>
  )
}

/**
 * Targets without listed findings, in one line each. Nothing to do about them but
 * to scan again. Those that were never scanned with success are apart, because
 * nobody knows whether they have findings.
 */
function QuietTargets({ title, tone, targets, scans, panels }: { title: string; tone: Tone; targets: Target[]; scans: Scans; panels: Panels }) {
  if (targets.length === 0) return null
  return (
    <Disclosure title={title} summary={count(targets.length, 'target')} tone={tone}>
      <ul aria-label={`Targets ${title.toLowerCase()}`}>
        {targets.map((target) => (
          <li key={target.image.image} className="border-b border-line/70 last:border-b-0">
            <TargetHeader target={target} scans={scans} panels={panels} />
            <ScanStatus scans={scans} id={scanKey(target.image)} name={target.title} className="px-4 pb-4 lg:px-5" />
          </li>
        ))}
      </ul>
    </Disclosure>
  )
}

function waiverLimit({ image, stack }: Waiver): string {
  const limits = [image && `image ${image}`, stack && `stack ${stack}`].filter(Boolean)
  return limits.length > 0 ? limits.join(', ') : 'everywhere'
}

/** The accepted vulnerabilities. They are changed with a commit, so the page has nothing to edit them with. */
function Waivers({ posture }: { posture: SecurityPosture }) {
  const { waivers, waivers_message: message } = posture
  if (waivers.length === 0 && !message) return null
  const expired = waivers.filter((waiver) => waiver.expired).length
  const summary = [`${waivers.length - expired} active`, expired > 0 && `${expired} expired`].filter(Boolean).join(' · ')
  return (
    <Disclosure title="CVE waivers" summary={message ? 'waivers.yaml cannot be used' : summary} tone={message || expired > 0 ? 'warn' : 'info'}>
      {message && <ErrorLine>{message}</ErrorLine>}
      <ul aria-label="CVE waivers">
        {waivers.map((waiver, index) => (
          <li key={`${index} ${waiver.cve_id}`} className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-line/70 px-4 py-3 last:border-b-0 lg:px-5">
            <b className="font-mono text-[12.5px] font-semibold">{waiver.cve_id}</b>
            <Pill tone={waiver.expired ? 'warn' : 'info'}>{waiver.expired ? 'Expired' : 'Active'}</Pill>
            <span className="text-[12px] text-faint">
              {waiverExpiry(waiver)} · {waiverLimit(waiver)} · {count(waiver.match_count, 'finding')}
            </span>
            <span className="basis-full text-[12.5px] text-muted [overflow-wrap:anywhere]">{waiver.reason}</span>
          </li>
        ))}
      </ul>
      <p className="border-t border-line/70 px-4 py-3 text-[12px] text-faint lg:px-5">
        Waivers are entries of <code className="font-mono text-muted">waivers.yaml</code> in the configuration repository. Change them with a commit, so that each has an
        author and a history.
      </p>
    </Disclosure>
  )
}

type SeverityFilter = Severity | 'all'

/**
 * Everything that threatens this server, and what to do about it: the pending
 * patches of the operating system, and the known vulnerabilities of the host
 * and of every image, by what they belong to and by whether a fix exists.
 */
export function SecurityPage() {
  const { launcher } = useAccount()
  const { posture: loaded, containers, views } = useContainerViews()
  const { data: posture, error } = loaded
  const scans = useScans()
  const panels = usePanels()
  const [requested, setScope] = useSearchParam('scope')
  const scope: Scope = scopes.find(({ value }) => value === requested)?.value ?? 'all'
  const [state, setState] = useState<FindingState>()
  const [severity, setSeverity] = useState<SeverityFilter>('all')
  const [query, setQuery] = useState('')

  const scan = posture?.last_scan
  const scanner = posture?.scanner
  const scannerState = scanner && toolState(scanner.status, 'Scanner ready')
  const services = platformStack(containers)
  const findings = scan?.vulnerabilities ?? []
  const scoped = findings.filter((finding) => inScope(finding, scope))
  const needle = query.trim().toLowerCase()
  const fits = (finding: Vulnerability) =>
    (state === undefined || findingState(finding) === state) &&
    (severity === 'all' || finding.severity === severity) &&
    matches(needle, [finding.id, finding.package, finding.title, finding.target, finding.stack_name, ...finding.container_names])
  const filtered = state !== undefined || severity !== 'all' || needle !== ''

  const byTarget = findingsByTarget(scan)
  const targets: Target[] = (scan?.images ?? [])
    .filter((image) => inScope(image, scope))
    .map((image) => {
      const ofTarget = byTarget.get(image.image) ?? []
      const view = image.scope === 'host' ? undefined : views.find(({ container }) => container.image === image.image)
      const service = services.find(({ container }) => container !== undefined && image.container_names.includes(container.name))
      const app = applicationOf(image.stack_name, launcher)?.name ?? image.stack_name
      const names = image.container_names.join(', ') || shortImage(image.image)
      const naming = {
        host: { title: 'Host OS', scopeLabel: 'Host' },
        platform: { title: service?.name ?? names, scopeLabel: ['Platform', image.stack_name].filter(Boolean).join(' · ') },
        app: { title: names, scopeLabel: ['App', app].filter(Boolean).join(' · ') },
      }
      return { image, findings: ofTarget, shown: ofTarget.filter(fits), view, ...naming[image.scope] }
    })
  const affected = targets.filter((target) => target.shown.length > 0)
  const quiet = filtered ? [] : targets.filter((target) => target.findings.length === 0)
  const unscanned = quiet.filter((target) => target.image.last_scanned_at === null)
  const scannedQuiet = quiet.filter((target) => target.image.last_scanned_at !== null)
  const clean = scannedQuiet.filter((target) => totalFindings(target.image.counts) === 0)
  // A long list keeps the most severe findings of all targets, so a target can have some and show none.
  const unlisted = scannedQuiet.filter((target) => totalFindings(target.image.counts) > 0)
  const total = scan ? totalFindings(scan.counts) : 0
  const note = () => {
    if (!scan) return undefined
    if (total > findings.length) return `The ${findings.length} most severe of ${total}`
    if (filtered) return `${affected.reduce((sum, target) => sum + target.shown.length, 0)} of ${count(scoped.length, 'finding')}`
    return `${count(scoped.length, 'finding')} in ${count(affected.length, 'target')}`
  }
  const open = (items: Vulnerability[]) => items.filter((finding) => !finding.waived).length
  const badge = (value: Scope) => {
    const items = findings.filter((finding) => inScope(finding, value))
    const worst: Tone = items.some((finding) => !finding.waived && finding.severity === 'critical') ? 'fail' : 'warn'
    return open(items) > 0 ? (
      <Badge tone={worst} detail="open findings">
        {open(items)}
      </Badge>
    ) : undefined
  }
  const everything = scans.runId(EVERYTHING)
  const other = scans.foreign && scans.foreign.id !== everything ? scans.foreign : undefined
  return (
    <Page
      title="Security"
      meta={
        <>
          {scan && (
            <span className="text-[12.5px] whitespace-nowrap text-faint">
              Last scan <time dateTime={scan.finished_at}>{ago(scan.finished_at)}</time> · {count(scan.target_count, 'target')}
            </span>
          )}
          {scannerState && scannerState.tone !== 'ok' && <Pill tone={scannerState.tone}>Scanner: {scannerState.label.toLowerCase()}</Pill>}
          {scan && scan.failed_target_count > 0 && <Pill tone="warn">{count(scan.failed_target_count, 'target')} not scanned</Pill>}
        </>
      }
      actions={
        <>
          <FilterField placeholder="Filter CVEs, packages, and containers…" value={query} onChange={setQuery} />
          <Button kind="primary" icon="scan" disabled={scans.busy || !scanner || scanner.status === 'unavailable'} onClick={() => void scans.start(EVERYTHING)}>
            {scanLabel(scans, EVERYTHING, 'Scan everything')}
          </Button>
        </>
      }
    >
      {panels.stepUpFailed && <Notice tone="fail">Your identity was not confirmed, so nothing was changed.</Notice>}
      {posture && error && <Notice tone="warn">{error} This is the last known state.</Notice>}
      {!posture && error && <Notice tone="fail">{error}</Notice>}
      {scanner?.message && <Notice tone="warn">{scanner.message}</Notice>}
      <Tabs
        label="Scope of Security"
        tabs={scopes.map(({ value, label }) => ({ value, label, badge: badge(value) }))}
        value={scope}
        onChange={(value) => setScope(value === 'all' ? undefined : value)}
      >
        <div className="mb-4 flex flex-col gap-3 empty:hidden">
          {scans.phase(EVERYTHING) === 'queued' && <RunQueued>Waiting for the host to accept the scan…</RunQueued>}
          {scans.failure(EVERYTHING) && <Notice tone="fail">{scans.failure(EVERYTHING)}</Notice>}
          {everything && <RunProgress key={everything} id={everything} log="closed" />}
          {other && <RunProgress key={other.id} id={other.id} log="closed" />}
        </div>
        {!posture && !error && <Empty>Loading the last scan…</Empty>}
        {posture && (
          <>
            <Kpis findings={scoped} selected={state} onSelect={setState} />
            <div className="mt-4">
              <FilterButtons
                label="Filter by severity"
                options={[
                  { value: 'all' as SeverityFilter, label: 'All', count: scoped.length },
                  ...rankedSeverities.map((value) => ({ value: value as SeverityFilter, ...severities[value], count: scoped.filter((finding) => finding.severity === value).length })),
                ]}
                value={severity}
                onChange={setSeverity}
              />
            </div>
            {(scope === 'all' || scope === 'host') && (
              <div className="mt-6">
                <HostUpdatesCard onApply={panels.forgetStepUp} />
              </div>
            )}
            <Section title="Vulnerabilities" note={note()}>
              {!scan && <Empty>Nothing has been scanned yet. Scan everything to see the known vulnerabilities of the host and of every image.</Empty>}
              {scan && affected.length === 0 && (
                <Empty>{scoped.length === 0 ? 'The last scan found no known vulnerabilities here.' : 'Nothing matches the filter.'}</Empty>
              )}
              <div className="flex flex-col gap-3.5">
                {affected.map((target) => (
                  <TargetCard key={target.image.image} target={target} scans={scans} panels={panels} />
                ))}
                <QuietTargets title="Not scanned" tone="warn" targets={unscanned} scans={scans} panels={panels} />
                <QuietTargets title="With findings that are not listed" tone="info" targets={unlisted} scans={scans} panels={panels} />
                <QuietTargets title="Without findings" tone="ok" targets={clean} scans={scans} panels={panels} />
                {scope === 'all' && <Waivers posture={posture} />}
              </div>
            </Section>
          </>
        )}
      </Tabs>
      <ContainerPanels panels={panels} views={views} scans={scans} />
    </Page>
  )
}
