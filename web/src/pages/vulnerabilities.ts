import { api, Topic, useCall } from '../api'
import { type Patch, PatchKind, Reach, type ScanTarget } from '../gen/nodekeep/v1/security_pb'

/** All that the last scan has found. */
export const useSecurity = () => useCall(['security'], (signal) => api.listVulnerabilities({}, { signal }), { topics: [Topic.SECURITY, Topic.WORKLOADS] })

/** How much the last scan has found. */
export const useSecuritySummary = () => useCall(['security', 'summary'], (signal) => api.getSecuritySummary({}, { signal }), { topics: [Topic.SECURITY, Topic.WORKLOADS] })

/** What can be scanned, with numbers of vulnerabilities. */
export const useScanTargets = () => useCall(['security', 'targets'], (signal) => api.listScanTargets({}, { signal }), { topics: [Topic.SECURITY, Topic.WORKLOADS] })

/** What was scanned of some containers. */
export const useTargetsOf = (containers: string[]) => useScanTargets().data?.targets.filter((target) => target.containers.some((container) => containers.includes(container))) ?? []

/** The rules for the node, and which of them it fulfills. */
export const useHardening = () => useCall(['hardening'], (signal) => api.listHardening({}, { signal }), { topics: [Topic.HARDENING] })

/** From where somebody can reach a target. */
export const reaches: Record<Reach, { title: string; text: string }> = {
  [Reach.UNSPECIFIED]: { title: '', text: '' },
  [Reach.CONTAINERS]: { title: 'Other containers', text: 'Only other containers reach it' },
  [Reach.HOME]: { title: 'Home', text: 'Reachable at home' },
  [Reach.INTERNET]: { title: 'Internet', text: 'Reachable from the internet' },
}

/** Says what a patch installs, such as "2.4.1 to 2.5.0". */
export function versionsOf(patch: Patch, target?: ScanTarget) {
  switch (patch.kind) {
    case PatchKind.REBUILD:
      return `${patch.from}, built again`
    case PatchKind.IMAGE_PACKAGE:
      return `${patch.from} to ${patch.to}, in ${target?.title ?? patch.target}`
    default:
      return `${patch.from} to ${patch.to}`
  }
}

/** What to think of before a version with a new first number. */
export const majorNote = 'A new first number, so read its notes first'

/** Says which version is there, such as "2.5.0 is there". */
export const newVersionOf = ({ kind, to }: Patch) => (kind === PatchKind.REBUILD ? `${to} was built again` : `${to} is there`)

/** Says how likely an attack within 30 days is, or nothing if nobody knows. */
export function likelihood({ likelihood }: { likelihood: number }) {
  if (likelihood === 0) return ''
  const percent = likelihood * 100
  return percent < 1 ? '< 1 %' : `${Math.round(percent)} %`
}
