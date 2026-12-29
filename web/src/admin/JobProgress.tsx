import { ErrorLine } from '../components/ui'
import type { StartJob } from '../lib/actions'
import { RunProgress, RunQueued } from './RunView'

type Job = Pick<StartJob, 'failure' | 'runId' | 'starting'> & { request?: unknown }

/** A job that was started: queued until the host accepts it, then its run. */
export function JobRun({ job }: { job: Omit<Job, 'failure'> }) {
  if (job.starting) return <RunQueued>{job.request ? 'Waiting for you to confirm your identity…' : undefined}</RunQueued>
  return job.runId ? <RunProgress key={job.runId} id={job.runId} /> : null
}

/**
 * What became of a job, within the card that starts it: queued until the host
 * accepts it, then its run, or why it could not be started.
 */
export function JobProgress({ job }: { job: Job }) {
  if (!job.failure && !job.runId && !job.starting) return null
  return (
    <div className="flex flex-col gap-3 p-3 lg:p-4">
      {job.failure && <ErrorLine>{job.failure}</ErrorLine>}
      <JobRun job={job} />
    </div>
  )
}
