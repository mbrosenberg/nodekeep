import { memo, useState } from 'react'
import { startScan, type CertificateStatus, type SecurityPosture, type SecurityScan, type Severity, type Vulnerability } from '../api/client'
import { Cell, Row, Table, type Column } from '../components/Table'
import { Button, Card, Empty, ErrorLine, Fact, FilterButtons, Message, Notice, Pill } from '../components/ui'
import { useStartJob } from '../lib/actions'
import { matches } from '../lib/filter'
import { count, dayAndTime } from '../lib/format'
import { certificateState, rankedSeverities, severities, toolState, usePosture } from '../lib/maintenance'
import type { Tone } from '../lib/tones'
import { JobProgress } from './JobProgress'

const PAGE = 25

const numberColors: Record<Tone, string> = { ok: 'text-mint', info: 'text-sky', warn: 'text-amber', fail: 'text-rose', muted: 'text-ink' }

function Counts({ counts }: { counts: SecurityScan['counts'] }) {
  return (
    <dl className="grid grid-cols-2 gap-2.5 p-4 sm:grid-cols-4">
      {rankedSeverities.map((severity) => (
        <div key={severity} className="flex flex-col-reverse rounded-xl border border-line bg-surface-2 px-3.5 py-3">
          <dt className="mt-1.5 text-[12px] text-muted">{severities[severity].label}</dt>
          <dd className={`text-[24px] leading-none font-bold tracking-[-0.02em] ${counts[severity] > 0 ? numberColors[severities[severity].tone] : 'text-faint'}`}>{counts[severity]}</dd>
        </div>
      ))}
    </dl>
  )
}

function PostureCard({ posture, error }: { posture?: SecurityPosture; error?: string }) {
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
          <Counts counts={scan.counts} />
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

const filters: { value: Severity | 'all'; label: string; tone?: Tone }[] = [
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
      <Cell wide>
        <b className="block font-mono text-[12.5px] font-semibold [overflow-wrap:anywhere]">{finding.id}</b>
        <span className="block text-[12px] text-faint lg:truncate" title={finding.title}>
          {finding.title}
        </span>
      </Cell>
      <Cell label="Package">
        <span className="font-mono text-xs [overflow-wrap:anywhere]">{finding.package}</span>
      </Cell>
      <Cell label="Installed → fixed">
        <span className="font-mono text-xs [overflow-wrap:anywhere]">
          <span className="text-muted">{finding.installed_version}</span> →{' '}
          {finding.fixed_version ? <span className="text-mint">{finding.fixed_version}</span> : <span className="font-sans text-faint">no fix yet</span>}
        </span>
      </Cell>
      <Cell label="Image">
        <span className="font-mono text-xs text-muted [overflow-wrap:anywhere]">{finding.target}</span>
      </Cell>
      <Cell label="Severity">
        <div className="lg:text-right">
          <Pill tone={tone}>{label}</Pill>
        </div>
      </Cell>
    </Row>
  )
}

/** There can be thousands of findings, and the page renders again with each event. */
const FindingsCard = memo(function FindingsCard({ scan, query }: { scan: SecurityScan; query: string }) {
  const [filter, setFilter] = useState<Severity | 'all'>('all')
  const [limit, setLimit] = useState(PAGE)
  const findings = scan.vulnerabilities
  const total = Object.values(scan.counts).reduce((sum, number) => sum + number, 0)
  const inFilter = (finding: Vulnerability, value: Severity | 'all') => value === 'all' || finding.severity === value
  const shown = findings.filter((finding) => inFilter(finding, filter) && matches(query, [finding.id, finding.package, finding.target, finding.title]))
  return (
    <Card
      title="Vulnerabilities"
      note={total > findings.length && `The ${findings.length} most severe of ${total}`}
      actions={
        <FilterButtons
          options={filters.map((option) => ({ ...option, count: findings.filter((finding) => inFilter(finding, option.value)).length }))}
          value={filter}
          onChange={(value) => {
            setFilter(value)
            setLimit(PAGE)
          }}
        />
      }
    >
      {shown.length === 0 ? (
        <Empty>{findings.length === 0 ? 'The last scan found no known vulnerabilities.' : 'Nothing matches the filter.'}</Empty>
      ) : (
        <Table label="Vulnerabilities" columns={columns}>
          {shown.slice(0, limit).map((finding, index) => (
            <Finding key={`${index} ${finding.id}`} finding={finding} />
          ))}
        </Table>
      )}
      {shown.length > limit && (
        <div className="border-t border-line p-3 text-center">
          <Button onClick={() => setLimit(limit + 4 * PAGE)}>Show more ({shown.length - limit})</Button>
        </div>
      )}
    </Card>
  )
})

/** What scans of the images have found, and the certificate of the reverse proxy. */
export function PostureSection({ query }: { query: string }) {
  const { data, error } = usePosture()
  return (
    <>
      {data && error && <Notice tone="warn">{error} This is the last known state.</Notice>}
      <div className="mb-4 grid gap-4 xl:grid-cols-[minmax(0,1.55fr)_minmax(0,1fr)]">
        <PostureCard posture={data} error={data ? undefined : error} />
        <CertificateCard certificate={data?.certificate} error={error} />
      </div>
      {data?.last_scan && (
        <div className="mb-4">
          <FindingsCard scan={data.last_scan} query={query} />
        </div>
      )}
    </>
  )
}
