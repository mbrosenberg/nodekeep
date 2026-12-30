import { Link } from '@tanstack/react-router'
import { Severity } from '../gen/nodekeep/v1/security_pb'
import { isIn } from './security-filter'
import { severities, severityNames } from './severity-names'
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

interface Numbers {
  critical: number
  high: number
  medium: number
  low: number
}

/** Numbers of vulnerabilities, the worst first. */
export function Counts({ numbers }: { numbers: Numbers }) {
  const text = severities.map(([kind]) => `${numbers[kind]} ${kind}`).join(', ')
  return (
    <span role="img" aria-label={text} title={text} className="inline-flex gap-1">
      {severities.map(([kind, severity]) => (
        <span key={kind} aria-hidden="true" className={`${numbers[kind] > 0 ? looks[severity] : 'text-muted'} min-w-6.5 rounded px-1.5 py-0.5 text-center text-xs font-semibold`}>
          {numbers[kind]}
        </span>
      ))}
    </span>
  )
}

/** The vulnerabilities in the images of a place such as "app/photos", with a link to them. */
export function ContainerCounts({ name, where }: { name: string; where: string }) {
  const targets = useScanTargets().data?.targets.filter((target) => target.scanTime && isIn(where, target)) ?? []
  if (targets.length === 0) return <span className="text-muted">not scanned</span>
  const numbers = { critical: 0, high: 0, medium: 0, low: 0 }
  for (const target of targets) for (const [kind] of severities) numbers[kind] += target[kind]
  return (
    <Link to="/security/cves" search={{ where }} aria-label={`Vulnerabilities of ${name}`}>
      <Counts numbers={numbers} />
    </Link>
  )
}
