import { api, Topic, useCall } from '../api'
import { type Patch, PatchKind, type ScanTarget } from '../gen/nodekeep/v1/security_pb'

/** All that the last scan has found. */
export const useSecurity = () => useCall(['security'], (signal) => api.listVulnerabilities({}, { signal }), { topics: [Topic.SECURITY, Topic.WORKLOADS] })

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

/** Says how likely an attack within 30 days is, or nothing if nobody knows. */
export function likelihood({ likelihood }: { likelihood: number }) {
  if (likelihood === 0) return ''
  const percent = likelihood * 100
  return percent < 1 ? '< 1 %' : `${Math.round(percent)} %`
}
