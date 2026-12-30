import { useMemo } from 'react'
import { findsIn, type Place } from './finds'
import { useJobs, usePlaybooks } from './use-automation'
import { useBackups } from './use-backups'
import { useImages, useVolumes } from './use-docker'
import { useNetwork } from './use-network'
import { useServices } from './use-node'
import { usePeople } from './use-people'
import { useSecrets } from './use-secrets'
import { useWorkloads } from './use-workloads'
import { useSecurity } from './vulnerabilities'

/** Everything that the search can find. Until somebody opens it, nothing is loaded for it. */
export function useFinds(pages: Place[], open: boolean) {
  const workloads = useWorkloads({ enabled: open })
  const network = useNetwork(open)
  const secrets = useSecrets(open)
  const people = usePeople(open)
  const jobs = useJobs(open)
  const playbooks = usePlaybooks(open)
  const services = useServices(open)
  const volumes = useVolumes(open)
  const images = useImages(open)
  const security = useSecurity(open)
  const backups = useBackups(open)
  const all = useMemo(() => {
    if (!open) return []
    return findsIn(pages, {
      workloads: workloads.data,
      network: network.data,
      secrets: secrets.data,
      people: people.data,
      jobs: jobs.data,
      playbooks: playbooks.data,
      services: services.data,
      volumes: volumes.data,
      images: images.data,
      security: security.data,
      backups: backups.data,
    })
  }, [pages, open, workloads.data, network.data, secrets.data, people.data, jobs.data, playbooks.data, services.data, volumes.data, images.data, security.data, backups.data])
  const parts = [workloads, network, secrets, people, jobs, playbooks, services, volumes, images, security, backups]
  return { all, loading: parts.some((part) => part.isLoading), failed: parts.some((part) => part.isError) }
}
