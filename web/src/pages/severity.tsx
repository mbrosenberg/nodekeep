import { Link, type LinkProps } from '@tanstack/react-router'
import { Severity } from '../gen/nodekeep/v1/security_pb'
import { count, number, sum } from '../ui/format'
import { RiskMark } from './risk'
import { riskLooks } from './risk-look'
import { isIn } from './security-filter'
import { type Numbers, severities, severityNames, totalOf } from './severity-names'
import { useScanTargets } from './vulnerabilities'

const looks: Record<Severity, string> = {
  [Severity.UNSPECIFIED]: 'bg-soft text-muted',
  [Severity.LOW]: 'bg-soft text-low',
  [Severity.MEDIUM]: 'bg-soft text-medium',
  [Severity.HIGH]: 'bg-high-bg text-high',
  [Severity.CRITICAL]: 'bg-critical text-on-critical',
}

export function SeverityMark({ severity }: { severity: Severity }) {
  return <span className={`${looks[severity]} inline-block rounded px-2 py-0.5 text-xs font-semibold`}>{severityNames[severity]}</span>
}

/** Numbers of vulnerabilities, the worst first. most is the number that fills the whole bar. */
export function SeverityBar({ numbers, most }: { numbers: Numbers; most?: number }) {
  const total = totalOf(numbers)
  const text = severities.map(([kind]) => `${numbers[kind]} ${kind}`).join(', ')
  return (
    <span role="img" aria-label={text} title={text} className="flex min-w-36 flex-col gap-1.5">
      <span className="flex items-center justify-between gap-4">
        <span className="font-semibold">{number(total)}</span>
        <span className="flex gap-3 text-xs">
          {severities.map(([kind]) => (
            <span key={kind} className={numbers[kind] > 0 ? riskLooks[kind].text : 'text-muted'}>
              {number(numbers[kind])}
            </span>
          ))}
        </span>
      </span>
      <span className="bg-soft block rounded-sm">
        {total > 0 && (
          <span className="flex h-2 gap-0.5 overflow-hidden rounded-sm" style={{ width: `${Math.max(3, (100 * total) / (most || total))}%` }}>
            {severities.map(([kind]) => numbers[kind] > 0 && <span key={kind} className={`min-w-0.5 ${riskLooks[kind].bg}`} style={{ flexGrow: numbers[kind] }} />)}
          </span>
        )}
      </span>
    </span>
  )
}

/** Says which color stands for what. */
export function Legend({ entries }: { entries: { title: string; bg: string }[] }) {
  return (
    <span aria-hidden="true" className="text-muted flex flex-wrap gap-x-4 gap-y-1 text-xs">
      {entries.map(({ title, bg }) => (
        <span key={title} className="flex items-center gap-1.5">
          <span className={`size-2 rounded-xs ${bg}`} />
          {title}
        </span>
      ))}
    </span>
  )
}

export function SeverityLegend() {
  return <Legend entries={severities.map(([kind, severity]) => ({ title: severityNames[severity], bg: riskLooks[kind].bg }))} />
}

/** The risk of a place such as "app/photos", with a link to its vulnerabilities. If brief, a phone does not show their number. */
export function PlaceRisk({ name, where, brief }: { name: string; where: string; brief?: boolean }) {
  const targets = useScanTargets().data?.targets.filter((target) => target.scanTime && isIn(where, target)) ?? []
  const [first, ...others] = targets
  if (!first) return <span className="text-muted">Not scanned</span>
  const link: LinkProps = others.length === 0 ? { to: '/security/place', search: { id: first.id } } : { to: '/security/cves', search: { where } }
  return (
    <Link {...link} aria-label={`Vulnerabilities of ${name}`} className="group inline-flex items-center gap-2.5">
      <RiskMark risk={Math.max(...targets.map((target) => target.risk))} />
      <span className={`group-hover:text-primary whitespace-nowrap ${brief ? 'max-md:hidden' : ''}`}>{count(sum(targets.map(totalOf)), 'CVE')}</span>
    </Link>
  )
}
