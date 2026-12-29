import { Empty, Notice } from '../components/ui'
import { useLive } from '../lib/live'
import { ContainersCard } from './ContainersCard'
import { GitBar } from './GitBar'
import { PageHeader } from './PageHeader'
import { StacksCard } from './StacksCard'

export function AppsPage({ query }: { query: string }) {
  const { git, containers, containersError } = useLive()
  return (
    <>
      <PageHeader title="Apps">The stacks in Git, what is running on this host, and where the two differ.</PageHeader>
      <GitBar />
      {containersError && <Notice tone="fail">{containersError}</Notice>}
      {containers && !containers.docker_available && (
        <Notice tone="warn">The host agent cannot reach Docker, so the state of the containers is unknown.</Notice>
      )}
      <div className="flex min-w-0 flex-col gap-4">
        {git && git.sync_state !== 'not_configured' && <StacksCard query={query} />}
        {!containers && !containersError && <Empty>Loading containers…</Empty>}
        {containers?.docker_available && <ContainersCard containers={containers.containers} query={query} />}
      </div>
    </>
  )
}
