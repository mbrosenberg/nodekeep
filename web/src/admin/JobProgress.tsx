import { ErrorLine } from '../components/ui'
import type { StartJob } from '../lib/actions'
import { RunProgress } from './RunView'

/** The run of a job, or why it could not be started, within the card that starts it. */
export function JobProgress({ job }: { job: StartJob }) {
  if (!job.failure && !job.runId) return null
  return (
    <div className="border-b border-line">
      {job.failure && <ErrorLine>{job.failure}</ErrorLine>}
      {job.runId && (
        <div className="p-3">
          <RunProgress key={job.runId} id={job.runId} />
        </div>
      )}
    </div>
  )
}
