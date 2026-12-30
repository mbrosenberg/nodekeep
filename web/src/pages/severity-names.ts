import { Severity } from '../gen/nodekeep/v1/security_pb'

export const severityNames: Record<Severity, string> = {
  [Severity.UNSPECIFIED]: 'Unknown', [Severity.LOW]: 'Low', [Severity.MEDIUM]: 'Medium', [Severity.HIGH]: 'High', [Severity.CRITICAL]: 'Critical',
}
