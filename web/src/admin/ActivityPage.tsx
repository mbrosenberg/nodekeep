import { AuditCard, RunsCard } from './history'
import { PageHeader } from './PageHeader'

export function ActivityPage({ query }: { query: string }) {
  return (
    <>
      <PageHeader title="Activity">
        What Nodekeep did and who asked for it. Each audit event contains the hash of the one before it, so later changes are noticeable.
      </PageHeader>
      <div className="flex flex-col gap-4">
        <RunsCard limit={100} query={query} />
        <AuditCard limit={100} query={query} hashes />
      </div>
    </>
  )
}
