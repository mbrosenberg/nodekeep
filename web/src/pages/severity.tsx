import { Link } from '@tanstack/react-router'
import { Severity } from '../gen/nodekeep/v1/security_pb'
import { useSecurity } from './vulnerabilities'

const names: Record<Severity, string> = {
  [Severity.UNSPECIFIED]: 'Unknown', [Severity.LOW]: 'Low', [Severity.MEDIUM]: 'Medium', [Severity.HIGH]: 'High', [Severity.CRITICAL]: 'Critical',
}
const looks: Record<Severity, string> = {
  [Severity.UNSPECIFIED]: 'bg-soft text-muted',
  [Severity.LOW]: 'bg-soft text-low',
  [Severity.MEDIUM]: 'bg-soft text-medium',
  [Severity.HIGH]: 'bg-high-bg text-high',
  [Severity.CRITICAL]: 'bg-critical text-on-critical',
}

export function SeverityMark({ severity }: { severity: Severity }) {
  return <span className={`${looks[severity]} inline-block rounded px-2 py-0.5 text-xs font-semibold`}>{names[severity]}</span>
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

/** The vulnerabilities of some images, with a link to them. */
export function ImageCounts({ images, name }: { images: string[]; name: string }) {
  const { data } = useSecurity()
  if (!data?.targets.some((target) => images.includes(target.id) && target.scanTime)) return <span className="text-muted">not scanned</span>
  const found = data.vulnerabilities.filter((item) => images.includes(item.target))
  const of = (...severities: Severity[]) => found.filter((item) => severities.includes(item.severity)).length
  return (
    <Link to="/security/cves" search={{ target: images.length === 1 ? images[0] : undefined, text: images.length === 1 ? undefined : name }} aria-label={`Vulnerabilities of ${name}`}>
      <Counts numbers={{ critical: of(Severity.CRITICAL), high: of(Severity.HIGH), medium: of(Severity.MEDIUM), low: of(Severity.LOW, Severity.UNSPECIFIED) }} />
    </Link>
  )
}
