import { Link } from '@tanstack/react-router'
import { Severity } from '../gen/nodekeep/v1/security_pb'
import { severityNames } from './severity-names'
import { useTargetsOf } from './vulnerabilities'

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

const kinds = [
  ['critical', Severity.CRITICAL],
  ['high', Severity.HIGH],
  ['medium', Severity.MEDIUM],
  ['low', Severity.LOW],
] as const

/** Numbers of vulnerabilities, the worst first. */
export function Counts({ numbers }: { numbers: Numbers }) {
  const text = kinds.map(([kind]) => `${numbers[kind]} ${kind}`).join(', ')
  return (
    <span role="img" aria-label={text} title={text} className="inline-flex gap-1">
      {kinds.map(([kind, severity]) => (
        <span key={kind} aria-hidden="true" className={`${numbers[kind] > 0 ? looks[severity] : 'text-muted'} min-w-6.5 rounded px-1.5 py-0.5 text-center text-xs font-semibold`}>
          {numbers[kind]}
        </span>
      ))}
    </span>
  )
}

interface ContainerCountsProps {
  containers: string[]
  name: string
  /** The place that these containers are for the filter under Security. */
  where: string
}

/** The vulnerabilities in the images of some containers, with a link to them. */
export function ContainerCounts({ containers, name, where }: ContainerCountsProps) {
  const targets = useTargetsOf(containers).filter((target) => target.scanTime)
  if (targets.length === 0) return <span className="text-muted">not scanned</span>
  const numbers = { critical: 0, high: 0, medium: 0, low: 0 }
  for (const target of targets) for (const [kind] of kinds) numbers[kind] += target[kind]
  return (
    <Link to="/security/cves" search={{ where }} aria-label={`Vulnerabilities of ${name}`}>
      <Counts numbers={numbers} />
    </Link>
  )
}
