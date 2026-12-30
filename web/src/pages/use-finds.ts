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
  const loaded = {
    workloads: useWorkloads({ enabled: open }),
    network: useNetwork(open),
    secrets: useSecrets(open),
    people: usePeople(open),
    jobs: useJobs(open),
    playbooks: usePlaybooks(open),
    services: useServices(open),
    volumes: useVolumes(open),
    images: useImages(open),
    security: useSecurity(open),
    backups: useBackups(open),
  }
  const [workloads, network, secrets, people, jobs, playbooks, services, volumes, images, security, backups] = [
    loaded.workloads.data, loaded.network.data, loaded.secrets.data, loaded.people.data, loaded.jobs.data, loaded.playbooks.data,
    loaded.services.data, loaded.volumes.data, loaded.images.data, loaded.security.data, loaded.backups.data,
  ]
  const all = useMemo(
    () => (open ? findsIn(pages, { workloads, network, secrets, people, jobs, playbooks, services, volumes, images, security, backups }) : []),
    [pages, open, workloads, network, secrets, people, jobs, playbooks, services, volumes, images, security, backups],
  )
  return { all, loading: Object.values(loaded).some((part) => part.isLoading) }
}
