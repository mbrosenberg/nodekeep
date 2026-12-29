import type { BackupsStatus, Baseline, BaselineControl, CertificateStatus, SecretsStatus, SecurityPosture, SecurityScan, Severity, ToolStatus, UpdatesStatus } from '../api/client'
import type { Status } from './containers'
import { count } from './format'
import { useFinishedRuns, useLive } from './live'
import { summarizeSecrets, openbaoState } from './secrets'
import type { Tone } from './tones'
import { useResource } from './useResource'

const REFRESH_MS = 60_000

/**
 * Vulnerabilities and the certificate. Only administrators may request it, like
 * the following. A scan changes it, and so does everything that replaces an image
 * or a package.
 */
export function usePosture() {
  return useResource('/api/v1/admin/posture', REFRESH_MS, useFinishedRuns('security.scan', 'image.update', 'stack.apply', 'updates.apply'))
}

export function useBackups() {
  return useResource('/api/v1/admin/backups', REFRESH_MS, useFinishedRuns('backup.run', 'backup.restore_test'))
}

export function useUpdates() {
  return useResource('/api/v1/admin/updates', REFRESH_MS, useFinishedRuns('updates.apply'))
}

export function useBaseline() {
  return useResource('/api/v1/admin/baseline', REFRESH_MS, useFinishedRuns('baseline.check', 'baseline.apply'))
}

/** How each container is confined. Whatever creates containers again can change it. */
export function useHardening() {
  return useResource('/api/v1/admin/hardening', REFRESH_MS, useFinishedRuns('stack.apply', 'image.update', 'container.restart'))
}

/** Which images have a newer tag in their registry. */
export function useImageUpdates() {
  return useResource('/api/v1/admin/image-updates', REFRESH_MS, useFinishedRuns('stack.apply', 'image.update'))
}

/** The firewall of the host, compared with firewall.yaml at the current commit. */
export function useFirewall() {
  const { git } = useLive()
  return useResource('/api/v1/admin/firewall', REFRESH_MS, `${useFinishedRuns('firewall.apply')} ${git?.commit?.sha}`)
}

/** The installed version of Nodekeep and the latest release. */
export function useSelfUpgrade() {
  return useResource('/api/v1/admin/self-upgrade', REFRESH_MS, useFinishedRuns('self.upgrade'))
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

export const controlStates: Record<BaselineControl['status'], Status> = {
  pass: { tone: 'ok', label: 'Pass' },
  drifted: { tone: 'warn', label: 'Drifted' },
  failed: { tone: 'fail', label: 'Failed' },
  unknown: { tone: 'muted', label: 'Unknown' },
}

/** The state of the whole baseline, which is that of the control that needs the most attention. */
export function baselineState({ controls, playbook, status }: Baseline): Status {
  if (playbook === '') return { tone: 'muted', label: 'Not set up' }
  const { tone, label } = controlStates[status]
  if (status === 'pass') return { tone, label: 'Compliant' }
  const affected = controls.filter((control) => control.status === status).length
  return { tone, label: affected === controls.length ? label : `${affected} ${status}` }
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

/** The worst severity of a scan. */
function worstFindings({ counts }: SecurityScan): Status {
  const worst = [...rankedSeverities, 'unknown' as const].find((severity) => counts[severity] > 0)
  if (!worst) return { tone: 'ok', label: 'no findings' }
  return { tone: severities[worst].tone, label: `${counts[worst]} ${worst}` }
}

/** The certificate, if it needs attention. */
function certificateProblem({ status }: CertificateStatus): Status[] {
  if (status === 'expired') return [{ tone: 'fail', label: 'certificate expired' }]
  if (status === 'expiring') return [{ tone: 'warn', label: 'certificate expiring' }]
  if (status === 'unavailable') return [{ tone: 'warn', label: 'certificate unknown' }]
  return []
}

/** The findings, and whether some may be missing because the scan has failed at least in part. */
function scanStates({ scanner, last_scan: scan }: SecurityPosture): Status[] {
  const states = scan ? [worstFindings(scan)] : []
  if (scanner.status === 'degraded' || (scan && scan.failed_target_count > 0)) states.push({ tone: 'warn', label: 'scan incomplete' })
  return states
}

const byUrgency: Tone[] = ['fail', 'warn', 'info', 'muted', 'ok']

/** The first of the most urgent states, for a line that has room for one. */
function mostUrgent(states: Status[]): Status | undefined {
  const tone = byUrgency.find((candidate) => states.some((state) => state.tone === candidate))
  return states.find((state) => state.tone === tone)
}

function combine(...parts: Status[]): Status {
  const worst = mostUrgent(parts)
  return { tone: worst?.tone ?? 'muted', label: parts.map(({ label }) => label).join(' · '), main: worst?.label }
}

/** One line about secrets, vulnerabilities, and the certificate, for the launcher. */
export function summarizeSecurity(secrets: SecretsStatus, posture: SecurityPosture | undefined): Status {
  const worst = posture && mostUrgent([...certificateProblem(posture.certificate), ...scanStates(posture)])
  return worst ? combine(openbaoState(secrets), worst) : summarizeSecrets(secrets)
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
  const states: Status[] = []
  if (updates.total_count > 0) states.push({ tone: updates.security_count > 0 ? 'warn' : 'info', label: count(updates.total_count, 'update') })
  if (updates.reboot_required) states.push({ tone: 'warn', label: 'reboot required' })
  const worst = mostUrgent(states)
  if (worst) return worst
  return updates.status === 'degraded' ? { tone: 'warn', label: 'updates unknown' } : { tone: 'ok', label: 'up to date' }
}

/** One line about backups and updates, for the launcher. */
export function summarizeAutomation(backups: BackupsStatus, updates: UpdatesStatus): Status {
  return combine(summarizeBackups(backups), summarizeUpdates(updates))
}
