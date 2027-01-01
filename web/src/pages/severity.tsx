import { Link, type LinkProps } from '@tanstack/react-router'
import { Severity } from '../gen/nodekeep/v1/security_pb'
import { count, number, sum } from '../ui/format'
import { linkToPlace } from './place-link'
import { RiskMark } from './risk'
import { riskLooks } from './risk-look'
import { isIn } from './security-filter'
import { type Numbers, severities, severityNames, totalOf } from './severity-names'
import { useScanTargets } from './vulnerabilities'

/** The worse it is, the higher its bar. */
const steps = { critical: 14, high: 11, medium: 8, low: 5 }

type Kind = keyof typeof steps

const Bar = ({ kind }: { kind: Kind }) => <span className={`w-1 flex-none rounded-xs ${riskLooks[kind].bg}`} style={{ height: steps[kind] }} />

export function SeverityMark({ severity }: { severity: Severity }) {
  const kind = severities.find(([, value]) => value === severity)?.[0]
  return (
    <span className="inline-flex items-baseline gap-2 whitespace-nowrap">
      {kind && <Bar kind={kind} />}
      {severityNames[severity]}
    </span>
  )
}

/** How many bars somebody can still count with a look. */
const mostBars = 12

/** Numbers of vulnerabilities, the worst first: one bar for each of a few, or the numbers. */
export function SeverityBar({ numbers }: { numbers: Numbers }) {
  const total = totalOf(numbers)
  if (total === 0) return null
  const text = severities.map(([kind]) => `${numbers[kind]} ${kind}`).join(', ')
  return (
    <span role="img" aria-label={text} title={text} className="inline-flex min-h-5 items-baseline gap-2.5 whitespace-nowrap">
      {total > mostBars ? (
        severities.map(([kind]) => numbers[kind] > 0 && <span key={kind} className={`font-medium ${riskLooks[kind].text}`}>{number(numbers[kind])}</span>)
      ) : (
        <>
          <span className="flex items-end gap-0.5">{severities.flatMap(([kind]) => Array.from({ length: numbers[kind] }, (_, index) => <Bar key={`${kind} ${index}`} kind={kind} />))}</span>
          <span>{total}</span>
        </>
      )}
    </span>
  )
}

/** Says which color stands for what. */
export function Legend({ entries }: { entries: { title: string; bg: string }[] }) {
  return (
    <span aria-hidden="true" className="text-bone-3 flex flex-wrap gap-x-4 gap-y-1 type-small">
      {entries.map(({ title, bg }) => (
        <span key={title} className="flex items-center gap-1.5">
          <span className={`h-2.5 w-1 rounded-xs ${bg}`} />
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
  if (!first) return <span className="text-bone-3">Not scanned</span>
  const link: LinkProps = others.length === 0 ? linkToPlace(first.id) : { to: '/security/cves', search: { where } }
  const total = sum(targets.map(totalOf))
  return (
    <Link {...link} aria-label={`Vulnerabilities of ${name}`} className="group inline-flex items-baseline gap-3">
      <RiskMark risk={Math.max(...targets.map((target) => target.risk))} />
      {total > 0 && <span className={`text-bone-2 group-hover:text-bone-1 whitespace-nowrap ${brief ? 'max-md:hidden' : ''}`}>{count(total, 'CVE')}</span>}
    </Link>
  )
}
