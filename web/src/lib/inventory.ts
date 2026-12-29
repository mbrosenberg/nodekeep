import type { Container, ContainerHardening, HardeningFact, ImageUpdate, ScannedImage, SecurityScan, StackRole, Vulnerability } from '../api/client'
import type { Status } from './containers'
import { dayOnly } from './format'
import { useLive } from './live'
import { rankedSeverities, severities, useHardening, useImageUpdates, usePosture } from './maintenance'

/** What can be done about a vulnerability. */
export type FindingState = 'fixable' | 'unfixable' | 'waived'

export function findingState(finding: Vulnerability): FindingState {
  if (finding.waived) return 'waived'
  return finding.fixed_version ? 'fixable' : 'unfixable'
}

export const findingStates: Record<FindingState, Status> = {
  fixable: { tone: 'ok', label: 'Fixable' },
  unfixable: { tone: 'muted', label: 'No fix yet' },
  waived: { tone: 'info', label: 'Waived' },
}

/** Until when a waiver holds. */
export function waiverExpiry({ expires_at: expiresAt, expired }: { expires_at: string | null; expired: boolean }): string {
  if (expiresAt === null) return 'never expires'
  return `${expired ? 'expired' : 'expires'} ${dayOnly(expiresAt)}`
}

/** The tag of an image reference, or an empty string if it names a digest only. */
export function imageTag(image: string): string {
  const name = image.split('@')[0] ?? ''
  const colon = name.lastIndexOf(':')
  return colon > name.lastIndexOf('/') ? name.slice(colon + 1) : ''
}

/** An image reference without its registry path, such as "traefik:3.8.1". */
export function shortImage(image: string): string {
  return (image.split('@')[0] ?? image).split('/').at(-1) ?? image
}

/** Everything that Nodekeep knows about one container. Each part is missing until it has loaded. */
export interface ContainerView {
  container: Container
  /** The last scan of its image. Undefined if the image was never a target. */
  image?: ScannedImage
  /** The listed vulnerabilities of its image, most severe first. */
  findings: Vulnerability[]
  update?: ImageUpdate
  hardening?: ContainerHardening
}

interface Sources {
  scan?: SecurityScan | null
  updates?: ImageUpdate[]
  hardening?: ContainerHardening[]
}

/** The listed vulnerabilities of each target of a scan, in the order of the scan: most severe first. */
export function findingsByTarget(scan: SecurityScan | null | undefined): Map<string, Vulnerability[]> {
  const groups = new Map<string, Vulnerability[]>()
  for (const finding of scan?.vulnerabilities ?? []) {
    const group = groups.get(finding.target)
    if (group) group.push(finding)
    else groups.set(finding.target, [finding])
  }
  return groups
}

/** Joins what the scan, the registries, and the container engine say about each container. */
export function containerViews(containers: Container[], { scan, updates = [], hardening = [] }: Sources): ContainerView[] {
  const findings = findingsByTarget(scan)
  return containers.map((container) => ({
    container,
    image: scan?.images.find((image) => image.image === container.image),
    findings: findings.get(container.image) ?? [],
    update:
      updates.find((update) => update.container_names.includes(container.name)) ??
      updates.find((update) => container.stack !== '' && update.stack === container.stack && update.service === container.service),
    hardening: hardening.find((item) => item.container_id === container.id) ?? hardening.find((item) => item.container_name === container.name),
  }))
}

/**
 * The containers of one scope, or all of them, each with what is known about
 * it. The posture comes along for pages that show more of it.
 */
export function useContainerViews(scope?: Container['scope']) {
  const { containers: list } = useLive()
  const posture = usePosture()
  const updates = useImageUpdates()
  const hardening = useHardening()
  const containers = (list?.containers ?? []).filter((container) => scope === undefined || container.scope === scope)
  const views = containerViews(containers, { scan: posture.data?.last_scan, updates: updates.data?.updates, hardening: hardening.data?.containers })
  return { posture, containers, views }
}

/** The newer tag of an image, if Nodekeep can change to it: the registry has one, and the configuration repository defines the image. */
export function updatableTag(update: ImageUpdate | undefined): string | undefined {
  return update?.update_available && update.managed ? update.available_tag || undefined : undefined
}

/** How many vulnerabilities a scan has counted, including those that a long list leaves out. */
export function totalFindings(counts: ScannedImage['counts']): number {
  return Object.values(counts).reduce((sum, number) => sum + number, 0)
}

export interface CveSummary extends Status {
  /** Vulnerabilities that no waiver covers. */
  open: number
  /** False if the image was never scanned, so that nothing is known. */
  scanned: boolean
}

/** The vulnerabilities of one image in a few words, such as "2 High · 1 fixable" or "Clean". */
export function cveSummary(image: ScannedImage | undefined, findings: Vulnerability[]): CveSummary {
  if (!image || image.last_scanned_at === null) {
    return { tone: image?.failed ? 'warn' : 'muted', label: image?.failed ? 'Scan failed' : 'Not scanned', open: 0, scanned: false }
  }
  const total = totalFindings(image.counts)
  // A long list leaves out the least severe findings. The counts still include them.
  const complete = findings.length >= total
  const open = findings.filter((finding) => !finding.waived)
  const fixable = open.filter((finding) => finding.fixed_version).length
  const count = (severity: Vulnerability['severity']) => (complete ? open.filter((finding) => finding.severity === severity).length : image.counts[severity])
  const worst = [...rankedSeverities, 'unknown' as const].find((severity) => count(severity) > 0)
  if (!worst) {
    const waived = findings.length - open.length
    return { tone: 'ok', label: waived > 0 ? `Clean · ${waived} waived` : 'Clean', open: 0, scanned: true }
  }
  const label = `${count(worst)} ${severities[worst].label}${fixable > 0 ? ` · ${fixable} fixable` : ''}`
  return { tone: severities[worst].tone, label, open: complete ? open.length : total, scanned: true }
}

const checkNames: Record<HardeningFact['check'], string> = {
  non_root: 'Runs without root',
  not_privileged: 'Not privileged',
  read_only_rootfs: 'Read-only root file system',
  no_docker_sock: 'No access to the container engine',
  caps_dropped: 'Capabilities dropped',
  no_new_privileges: 'No new privileges',
  memory_limit_set: 'Memory limit set',
  isolated_from_control_net: 'Outside the control network',
  no_public_ports: 'No public ports',
}

/** The name of a check. A newer server may report others. */
export function checkName(check: string): string {
  return (checkNames as Partial<Record<string, string>>)[check] ?? check
}

const roleNames: Record<StackRole, string> = {
  ingress: 'Reverse proxy',
  dns: 'Name server',
  identity: 'Identity provider',
  'secret-store': 'Secret store',
  'control-plane': 'Control plane',
  app: 'Application',
}

export function roleName(role: string): string {
  return (roleNames as Partial<Record<string, string>>)[role] ?? role
}

/**
 * The checks of one container in one line, such as "8/9 passed · 1 expected for
 * its role". A check that does not pass is expected if the role of the stack
 * requires it, and a finding otherwise.
 */
export function hardeningSummary({ facts }: Pick<ContainerHardening, 'facts'>): Status {
  const passed = facts.filter((fact) => fact.passed).length
  const expected = facts.filter((fact) => !fact.passed && fact.expected).length
  const findings = facts.length - passed - expected
  const parts = [`${passed}/${facts.length} passed`]
  if (findings > 0) parts.push(`${findings} to fix`)
  if (expected > 0) parts.push(`${expected} expected for its role`)
  return { tone: findings > 0 ? 'warn' : 'ok', label: parts.join(' · ') }
}

/** Facts that need attention first, then expected exceptions, then what passed. */
export function sortedFacts(facts: HardeningFact[]): HardeningFact[] {
  const rank = (fact: HardeningFact) => (fact.passed ? 2 : fact.expected ? 1 : 0)
  return facts.toSorted((a, b) => rank(a) - rank(b))
}
