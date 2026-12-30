import { api, Topic, useCall } from '../api'

/** All that the last scan has found. */
export const useSecurity = (enabled = true) => useCall(['security'], (signal) => api.listVulnerabilities({}, { signal }), { topics: [Topic.SECURITY, Topic.WORKLOADS], enabled })

/** How much the last scan has found. */
export const useSecuritySummary = () => useCall(['security', 'summary'], (signal) => api.getSecuritySummary({}, { signal }), { topics: [Topic.SECURITY, Topic.WORKLOADS] })

/** What can be scanned, with numbers of vulnerabilities. */
export const useScanTargets = () => useCall(['security', 'targets'], (signal) => api.listScanTargets({}, { signal }), { topics: [Topic.SECURITY, Topic.WORKLOADS] })

/** What was scanned of some containers. */
export const useTargetsOf = (containers: string[]) => useScanTargets().data?.targets.filter((target) => target.containers.some((container) => containers.includes(container))) ?? []

/** The rules for the node, and which of them it fulfills. */
export const useHardening = () => useCall(['hardening'], (signal) => api.listHardening({}, { signal }), { topics: [Topic.HARDENING] })
