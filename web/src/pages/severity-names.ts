import { Severity } from '../gen/nodekeep/v1/security_pb'

/** How a patch or a target names its numbers of vulnerabilities, the worst first. */
export const severities = [
  ['critical', Severity.CRITICAL],
  ['high', Severity.HIGH],
  ['medium', Severity.MEDIUM],
  ['low', Severity.LOW],
] as const

export const severityNames: Record<Severity, string> = {
  [Severity.UNSPECIFIED]: 'Unknown', [Severity.LOW]: 'Low', [Severity.MEDIUM]: 'Medium', [Severity.HIGH]: 'High', [Severity.CRITICAL]: 'Critical',
}
