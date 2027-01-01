import { api, Topic, useCall } from '../api'
import { targetsOf } from './patches'

/** All that the last scan has found. */
export const useSecurity = (enabled = true) => useCall(['security'], (signal) => api.listVulnerabilities({}, { signal }), { topics: [Topic.SECURITY, Topic.WORKLOADS], enabled })

/** All that is known about one vulnerability. */
export const useVulnerability = (id: string) => useCall(['vulnerability', id], (signal) => api.getVulnerability({ id }, { signal }), { topics: [Topic.SECURITY, Topic.WORKLOADS] })

/** How much the last scan has found. */
export const useSecuritySummary = () => useCall(['security', 'summary'], (signal) => api.getSecuritySummary({}, { signal }), { topics: [Topic.SECURITY, Topic.WORKLOADS] })

/** What can be scanned, with numbers of vulnerabilities. */
export const useScanTargets = () => useSecuritySummary()

/** What was scanned of some containers. */
export const useTargetsOf = (containers: string[]) => targetsOf(useScanTargets().data?.targets ?? [], containers)

/** The rules for the node, and which of them it fulfills. One of them is about the containers of now. */
export const useHardening = () => useCall(['hardening'], (signal) => api.listHardening({}, { signal }), { topics: [Topic.HARDENING, Topic.WORKLOADS] })
