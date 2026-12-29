import { memo, useReducer } from 'react'
import { startScan, type CertificateStatus, type SecurityPosture, type SecurityScan, type Severity, type Vulnerability } from '../api/client'
import { Cell, Row, Table, type Column } from '../components/Table'
import { Button, Card, Empty, ErrorLine, Fact, FilterButtons, Message, Notice, Pill, Select } from '../components/ui'
import { useStartJob } from '../lib/actions'
import { matches } from '../lib/filter'
import { count, dayAndTime } from '../lib/format'
import { certificateState, rankedSeverities, severities, toolState } from '../lib/maintenance'
import type { Tone } from '../lib/tones'
import type { ResourceState } from '../lib/useResource'
import { JobProgress } from './JobProgress'

const PAGE = 25

const numberColors: Record<Tone, string> = { ok: 'text-mint', info: 'text-sky', warn: 'text-amber', fail: 'text-rose', muted: 'text-ink' }

/** Severities that the table shows. Urgent means critical and high. */
type SeverityFilter = Severity | 'urgent' | 'all'

/** What the user has chosen to see of the findings. */
interface View {
  /** Undefined until the user chooses: what is best to show depends on the findings. */
  severity?: SeverityFilter
  image: string
  limit: number
}

const initialView: View = { image: '', limit: PAGE }

/** Another filter starts again with the first page. */
function changeView(view: View, change: Partial<View>): View {
  return { ...view, limit: PAGE, ...change }
}

function hasSeverity(finding: Vulnerability, filter: SeverityFilter): boolean {
  if (filter === 'urgent') return finding.severity === 'critical' || finding.severity === 'high'
  return filter === 'all' || finding.severity === filter
}

/**
 * The severities to show unless the user chooses. Hundreds of minor findings would
 * hide the few that matter, but a search must not miss any.
 */
function defaultSeverity(findings: Vulnerability[], query: string): SeverityFilter {
  return query === '' && findings.some((finding) => hasSeverity(finding, 'urgent')) ? 'urgent' : 'all'
}

/** The number of findings of each severity. Each is a filter for the table, and selecting it again removes the filter. */
function Counts({ counts, selected, onSelect }: { counts: SecurityScan['counts']; selected?: SeverityFilter; onSelect: (severity: SeverityFilter | undefined) => void }) {
  return (
    <div role="group" aria-label="Findings by severity" className="grid grid-cols-4 gap-2 p-3 sm:gap-2.5 sm:p-4">
      {rankedSeverities.map((severity) => {
        const { label, tone } = severities[severity]
        const pressed = severity === selected
        return (
          <button
            key={severity}
            type="button"
            aria-pressed={pressed}
            onClick={() => onSelect(pressed ? undefined : severity)}
            className={`flex min-w-0 flex-col-reverse rounded-xl border px-2.5 py-3 text-left sm:px-3.5 ${
              pressed ? 'border-mint/60 bg-raised ring-1 ring-mint/60' : 'border-line bg-surface-2 hover:border-line-strong hover:bg-raised'
            }`}
          >
            <span className={`mt-1.5 truncate text-[12px] ${pressed ? 'text-ink' : 'text-muted'}`}>{label}</span>{' '}
            <span className={`text-[20px] leading-none font-bold tracking-[-0.02em] sm:text-[24px] ${counts[severity] > 0 ? numberColors[tone] : 'text-faint'}`}>{counts[severity]}</span>
          </button>
        )
      })}
    </div>
  )
}

function PostureCard({ posture, error, severity, onSeverity }: { posture?: SecurityPosture; error?: string; severity?: SeverityFilter; onSeverity: (severity: SeverityFilter | undefined) => void }) {
  const job = useStartJob('security.scan')
  const scanner = posture?.scanner
  const scan = posture?.last_scan
  const state = scanner && toolState(scanner.status, 'Scanner ready')
  return (
    <Card
      title="Security posture"
      note="Trivy"
      actions={
        <>
          {state && <Pill tone={state.tone}>{state.label}</Pill>}
          <Button kind="primary" icon="search" disabled={job.busy || !scanner || scanner.status === 'unavailable'} onClick={() => void job.start(startScan)}>
            {job.busy ? 'Scanning…' : 'Scan now'}
          </Button>
        </>
      }
    >
      <JobProgress job={job} />
      {error && <ErrorLine>{error}</ErrorLine>}
      {!posture && !error && <Empty>Loading the last scan…</Empty>}
      {scanner?.message && <Message>{scanner.message}</Message>}
      {posture && !scan && <Empty>No image has been scanned yet.</Empty>}
      {scan && (
        <>
          <Counts counts={scan.counts} selected={severity} onSelect={onSeverity} />
          <p className="px-4 pb-3.5 text-[12.5px] text-faint">
            {count(scan.target_count, 'image')} scanned, <time dateTime={scan.finished_at}>{dayAndTime(scan.finished_at)}</time>
            {scan.counts.unknown > 0 && ` · ${scan.counts.unknown} of unknown severity`}
            {scan.failed_target_count > 0 && <span className="text-amber"> · {count(scan.failed_target_count, 'image')} could not be scanned</span>}
          </p>
        </>
      )}
    </Card>
  )
}

function remaining(days: number): string {
  if (days < 0) return 'No longer valid'
  return days === 0 ? 'Less than a day left' : `${count(days, 'day')} left`
}

function CertificateCard({ certificate, error }: { certificate?: CertificateStatus; error?: string }) {
  const state = certificate && certificateState(certificate)
  return (
    <Card title="TLS certificate" actions={state && <Pill tone={state.tone}>{state.label}</Pill>}>
      {error && !certificate && <ErrorLine>{error}</ErrorLine>}
      {!certificate && !error && <Empty>Loading the certificate…</Empty>}
      {certificate?.status === 'not_configured' && (
        <p className="px-4 py-5 text-[13px] text-muted">
          Start nodekeep-agent with <code className="font-mono text-ink">--certificate-file</code> to watch when the certificate of your reverse proxy expires.
        </p>
      )}
      {certificate?.message && <Message>{certificate.message}</Message>}
      {certificate?.expires_at && (
        <dl>
          <Fact name="Domain">
            <span className="font-mono text-xs">{certificate.subject || certificate.dns_names[0]}</span>
          </Fact>
          <Fact name="Expires">
            {certificate.days_remaining !== null && <b className="block font-semibold">{remaining(certificate.days_remaining)}</b>}
            <time dateTime={certificate.expires_at} className="text-[12px] text-faint">
              {new Date(certificate.expires_at).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric' })}
            </time>
          </Fact>
          <Fact name="Issuer">{certificate.issuer || 'Unknown'}</Fact>
          {certificate.dns_names.length > 0 && (
            <Fact name="Valid for">
              <span className="font-mono text-xs">{certificate.dns_names.join(', ')}</span>
            </Fact>
          )}
        </dl>
      )}
    </Card>
  )
}

const filters: { value: SeverityFilter; label: string; tone?: Tone }[] = [
  { value: 'urgent', label: 'Critical & High' },
  { value: 'all', label: 'All' },
  ...rankedSeverities.map((severity) => ({ value: severity, ...severities[severity] })),
]

const columns: Column[] = [
  { title: 'Vulnerability', width: 'w-[34%]' },
  { title: 'Package', width: 'w-[15%]' },
  { title: 'Installed → fixed', width: 'w-[21%]' },
  { title: 'Image', width: 'w-[18%]' },
  { title: 'Severity', right: true },
]

function Finding({ finding }: { finding: Vulnerability }) {
  const { tone, label } = severities[finding.severity]
  return (
    <Row>
      <Cell label="Vulnerability" place="title">
        <b className="block font-mono text-[12.5px] font-semibold [overflow-wrap:anywhere]">{finding.id}</b>
        <span className="block text-[12px] text-faint lg:truncate" title={finding.title}>
          {finding.title}
        </span>
      </Cell>
      <Cell label="Package">
        <span className="font-mono text-xs [overflow-wrap:anywhere]">{finding.package}</span>
      </Cell>
      <Cell label="Installed → fixed" place="wide">
        <span className="font-mono text-xs [overflow-wrap:anywhere]">
          <span className="text-muted">{finding.installed_version}</span> →{' '}
          {finding.fixed_version ? <span className="text-mint">{finding.fixed_version}</span> : <span className="font-sans text-faint">no fix yet</span>}
        </span>
      </Cell>
      <Cell label="Image">
        <span className="font-mono text-xs text-muted [overflow-wrap:anywhere]">{finding.target}</span>
      </Cell>
      <Cell label="Severity" place="status">
        <div className="lg:text-right">
          <Pill tone={tone}>{label}</Pill>
        </div>
      </Cell>
    </Row>
  )
}

/** There can be thousands of findings, and the page renders again with each event. */
const FindingsCard = memo(function FindingsCard({ scan, query, view, onView }: { scan: SecurityScan; query: string; view: View; onView: (change: Partial<View>) => void }) {
  const findings = scan.vulnerabilities
  const total = Object.values(scan.counts).reduce((sum, number) => sum + number, 0)
  const images = [...new Set(findings.map(({ target }) => target))].sort()
  // The next scan may not know the image any more.
  const image = images.includes(view.image) ? view.image : ''
  const ofImage = image ? findings.filter(({ target }) => target === image) : findings
  const urgent = findings.some((finding) => hasSeverity(finding, 'urgent'))
  const chosen = view.severity === 'urgent' && !urgent ? undefined : view.severity
  const severity = chosen ?? defaultSeverity(ofImage, query)
  const shown = ofImage.filter((finding) => hasSeverity(finding, severity) && matches(query, [finding.id, finding.package, finding.target, finding.title]))
  return (
    <Card
      title="Vulnerabilities"
      note={total > findings.length && `The ${findings.length} most severe of ${total}`}
      actions={
        <>
          {images.length > 0 && (
            <Select
              label="Image"
              all="All images"
              options={Object.fromEntries(images.map((name) => [name, name]))}
              value={image}
              onChange={(value) => onView({ image: value })}
            />
          )}
          <FilterButtons
            options={filters
              .filter(({ value }) => value !== 'urgent' || urgent)
              .map((option) => ({ ...option, count: ofImage.filter((finding) => hasSeverity(finding, option.value)).length }))}
            value={severity}
            onChange={(value) => onView({ severity: value })}
          />
        </>
      }
    >
      {shown.length === 0 ? (
        <Empty>{findings.length === 0 ? 'The last scan found no known vulnerabilities.' : 'Nothing matches the filter.'}</Empty>
      ) : (
        <Table label="Vulnerabilities" columns={columns}>
          {shown.slice(0, view.limit).map((finding, index) => (
            <Finding key={`${index} ${finding.id}`} finding={finding} />
          ))}
        </Table>
      )}
      {shown.length > view.limit && (
        <div className="border-t border-line p-3 text-center">
          <Button onClick={() => onView({ limit: view.limit + 4 * PAGE })}>Show more ({shown.length - view.limit})</Button>
        </div>
      )}
    </Card>
  )
})

/** What scans of the images have found, and the certificate of the reverse proxy. */
export function PostureSection({ query, posture: { data, error } }: { query: string; posture: ResourceState<SecurityPosture> }) {
  const [view, setView] = useReducer(changeView, initialView)
  return (
    <>
      {data && error && <Notice tone="warn">{error} This is the last known state.</Notice>}
      <div className="mb-4 grid gap-4 xl:grid-cols-[minmax(0,1.55fr)_minmax(0,1fr)]">
        <PostureCard
          posture={data}
          error={data ? undefined : error}
          severity={view.severity}
          onSeverity={(severity) => setView({ severity })}
        />
        <CertificateCard certificate={data?.certificate} error={error} />
      </div>
      {data?.last_scan && (
        <div className="mb-4">
          <FindingsCard scan={data.last_scan} query={query} view={view} onView={setView} />
        </div>
      )}
    </>
  )
}
