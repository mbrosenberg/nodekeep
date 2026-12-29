import type { Severity, Vulnerability } from '../api/client'
import { Pill } from '../components/ui'
import { findingState, findingStates, waiverExpiry } from '../lib/inventory'
import { severities } from '../lib/maintenance'

export function SeverityPill({ severity }: { severity: Severity }) {
  const { tone, label } = severities[severity]
  return <Pill tone={tone}>{label}</Pill>
}

/** Whether a vulnerability can be fixed, cannot yet, or is accepted. */
export function StatePill({ finding }: { finding: Vulnerability }) {
  const { tone, label } = findingStates[findingState(finding)]
  return <Pill tone={tone}>{label}</Pill>
}

/** The installed version and the first one without the vulnerability. */
export function Versions({ finding }: { finding: Pick<Vulnerability, 'installed_version' | 'fixed_version'> }) {
  return (
    <span className="font-mono text-xs [overflow-wrap:anywhere]">
      <span className="text-muted">{finding.installed_version}</span>{' '}
      <span aria-hidden="true" className="text-faint">
        →
      </span>
      <span className="sr-only">fixed in</span>{' '}
      {finding.fixed_version ? <span className="text-mint">{finding.fixed_version}</span> : <span className="font-sans text-faint">no fix yet</span>}
    </span>
  )
}

/** Why a vulnerability is accepted, and until when. An expired waiver no longer covers it. */
export function WaiverNote({ finding: { waiver } }: { finding: Pick<Vulnerability, 'waiver'> }) {
  if (!waiver) return null
  return (
    <p className={`rounded-lg border px-3 py-2 text-[12.5px] ${waiver.expired ? 'border-amber/30 bg-amber/7 text-muted' : 'border-line bg-raised/60 text-muted'}`}>
      <b className={`font-medium ${waiver.expired ? 'text-gold' : 'text-ink'}`}>{waiver.expired ? 'Waiver expired' : 'Waived'}</b> · {waiverExpiry(waiver)}
      <span className="mt-0.5 block [overflow-wrap:anywhere]">{waiver.reason}</span>
    </p>
  )
}
