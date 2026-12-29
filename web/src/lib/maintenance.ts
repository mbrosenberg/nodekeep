import type { BackupsStatus, CertificateStatus, SecretsStatus, SecurityPosture, SecurityScan, Severity, ToolStatus, UpdatesStatus } from '../api/client'
import type { Status } from './containers'
import { count } from './format'
import { useFinishedRuns } from './live'
import { summarizeSecrets, openbaoState } from './secrets'
import type { Tone } from './tones'
import { useResource } from './useResource'

const REFRESH_MS = 60_000

/** Vulnerabilities and the certificate. Only administrators may request it, like the following. */
export function usePosture() {
  return useResource('/api/v1/admin/posture', REFRESH_MS, useFinishedRuns('security.scan'))
}

export function useBackups() {
  return useResource('/api/v1/admin/backups', REFRESH_MS, useFinishedRuns('backup.run', 'backup.restore_test'))
}

export function useUpdates() {
  return useResource('/api/v1/admin/updates', REFRESH_MS, useFinishedRuns('updates.apply'))
}

/** Severities that are known, most severe first. */
export const rankedSeverities = ['critical', 'high', 'medium', 'low'] as const

export const severities: Record<Severity, Status> = {
  critical: { tone: 'fail', label: 'Critical' },
  high: { tone: 'warn', label: 'High' },
  medium: { tone: 'info', label: 'Medium' },
  low: { tone: 'muted', label: 'Low' },
  unknown: { tone: 'muted', label: 'Unknown' },
}

export function toolState(status: ToolStatus, ready: string): Status {
  switch (status) {
    case 'ready':
      return { tone: 'ok', label: ready }
    case 'degraded':
      return { tone: 'warn', label: 'Needs attention' }
    case 'unavailable':
      return { tone: 'muted', label: 'Unavailable' }
  }
}

export function certificateState({ status }: CertificateStatus): Status {
  switch (status) {
    case 'valid':
      return { tone: 'ok', label: 'Valid' }
    case 'expiring':
      return { tone: 'warn', label: 'Expires soon' }
    case 'expired':
      return { tone: 'fail', label: 'Expired' }
    case 'unavailable':
      return { tone: 'warn', label: 'Unavailable' }
    case 'not_configured':
      return { tone: 'muted', label: 'Not set up' }
  }
}

export function backupsState({ status }: BackupsStatus): Status {
  switch (status) {
    case 'healthy':
      return { tone: 'ok', label: 'Healthy' }
    case 'degraded':
      return { tone: 'fail', label: 'Needs attention' }
    case 'unavailable':
      return { tone: 'warn', label: 'Unavailable' }
    case 'not_configured':
      return { tone: 'muted', label: 'Not set up' }
  }
}

export function updatesState({ status, total_count: total }: UpdatesStatus): Status {
  if (status === 'ready' && total > 0) return { tone: 'info', label: 'Updates pending' }
  return toolState(status, 'Up to date')
}

/** The worst severity of a scan. */
function worstFindings({ counts }: SecurityScan): Status {
  const worst = [...rankedSeverities, 'unknown' as const].find((severity) => counts[severity] > 0)
  if (!worst) return { tone: 'ok', label: 'no findings' }
  return { tone: severities[worst].tone, label: `${counts[worst]} ${worst}` }
}

const byUrgency: Tone[] = ['fail', 'warn', 'info', 'muted', 'ok']

function combine(...parts: Status[]): Status {
  const tone = byUrgency.find((candidate) => parts.some((part) => part.tone === candidate)) ?? 'muted'
  return { tone, label: parts.map(({ label }) => label).join(' · ') }
}

/** One line about secrets, vulnerabilities, and the certificate, for the launcher. */
export function summarizeSecurity(secrets: SecretsStatus, posture: SecurityPosture | undefined): Status {
  const { status } = posture?.certificate ?? {}
  if (status === 'expired') return combine(openbaoState(secrets), { tone: 'fail', label: 'certificate expired' })
  if (status === 'expiring') return combine(openbaoState(secrets), { tone: 'warn', label: 'certificate expiring' })
  if (posture?.last_scan) return combine(openbaoState(secrets), worstFindings(posture.last_scan))
  return summarizeSecrets(secrets)
}

function summarizeBackups(backups: BackupsStatus): Status {
  if (backups.status === 'not_configured') return { tone: 'muted', label: 'No backups' }
  if (backups.status === 'unavailable') return { tone: 'warn', label: 'Backups unavailable' }
  if (backups.last_backup?.status === 'failed') return { tone: 'fail', label: 'Backup failed' }
  if (backups.last_restore_test?.status === 'failed') return { tone: 'fail', label: 'Restore test failed' }
  if (backups.status === 'degraded') return { tone: 'fail', label: 'Backups need attention' }
  if (backups.snapshot_count === 0) return { tone: 'warn', label: 'No backup yet' }
  if (!backups.last_restore_test) return { tone: 'warn', label: 'Backup not tested' }
  return { tone: 'ok', label: 'Backup verified' }
}

function summarizeUpdates(updates: UpdatesStatus): Status {
  if (updates.status === 'unavailable') return { tone: 'muted', label: 'updates unknown' }
  if (updates.total_count > 0) return { tone: updates.security_count > 0 ? 'warn' : 'info', label: count(updates.total_count, 'update') }
  if (updates.reboot_required) return { tone: 'warn', label: 'reboot required' }
  return updates.status === 'degraded' ? { tone: 'warn', label: 'updates unknown' } : { tone: 'ok', label: 'up to date' }
}

/** One line about backups and updates, for the launcher. */
export function summarizeAutomation(backups: BackupsStatus, updates: UpdatesStatus): Status {
  return combine(summarizeBackups(backups), summarizeUpdates(updates))
}
