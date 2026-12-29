import { useState } from 'react'
import { applyImageUpdate, imageUpdatePath, type ImageUpdate } from '../api/client'
import { Drawer } from '../components/Drawer'
import { Button, Empty, ErrorLine, Notice, Version } from '../components/ui'
import { useProtectedRun } from '../lib/actions'
import { shortSha } from '../lib/git'
import { useLive } from '../lib/live'
import { useResource } from '../lib/useResource'
import { JobRun } from './JobProgress'
import { StepUpModal } from './StepUpModal'

/**
 * The change of an image tag in the configuration repository: first the review
 * of what the commit would contain, then the apply after a step-up, as a run.
 */
export function ImageUpdateDrawer({ update: offered, onClose }: { update: ImageUpdate; onClose: () => void }) {
  // The update as it was when the drawer opened. Once the run has applied it, the registry has nothing newer, and a review of nothing would fail.
  const [update] = useState(offered)
  const tag = update.available_tag ?? ''
  const job = useProtectedRun()
  const { runs } = useLive()
  const { data: review, error } = useResource(imageUpdatePath(update.stack, update.service, tag))
  const finished = job.runId !== undefined && runs[job.runId]?.status === 'succeeded'
  // Once the host has the request, closing the drawer does not take it back.
  const started = job.starting || job.runId !== undefined
  const name = `${update.stack}/${update.service}`
  return (
    <Drawer
      title={`Update image of ${update.container_names.join(', ') || name}`}
      subtitle={review?.path ?? name}
      status={<Version from={update.current_tag || 'current'} to={tag} />}
      // A click next to the drawer must not hide a run in progress.
      closeOnBackdrop={!job.busy}
      onClose={onClose}
      footer={
        <>
          <p className="min-w-0 flex-1 basis-40 text-[12px] text-faint">
            {finished ? 'The stack runs the new image.' : 'Commits the new tag and applies the stack. Users may notice a short interruption.'}
          </p>
          <Button onClick={onClose}>{started ? 'Close' : 'Cancel'}</Button>
          {!finished && (
            <Button kind="primary" icon="lock" disabled={!review || job.busy} onClick={() => review && void job.start(() => applyImageUpdate(review, tag))}>
              {job.busy ? 'Updating…' : 'Update image'}
            </Button>
          )}
        </>
      }
    >
      {job.failure && <Notice tone="fail">{job.failure}</Notice>}
      {(job.starting || job.runId) && (
        <div className="mb-5">
          <JobRun job={job} />
        </div>
      )}
      {error && !review && !job.runId && <ErrorLine>{error}</ErrorLine>}
      {!review && !error && <Empty>Preparing the review…</Empty>}
      {review && (
        <>
          <h3 className="section-label mb-2">Change to review</h3>
          <div className="overflow-hidden rounded-xl border border-line bg-surface">
            <p className="flex flex-wrap items-center justify-between gap-2 border-b border-line/70 px-3.5 py-2.5 font-mono text-[12px] text-muted">
              <span className="[overflow-wrap:anywhere]">{review.path}</span>
              <span className="text-faint">line {review.line}</span>
            </p>
            <div role="group" aria-label="Image" className="font-mono text-[12.5px] [overflow-wrap:anywhere]">
              <p className="bg-red/7 px-3.5 py-2 text-rose">
                <span aria-hidden="true">− </span>
                <span className="sr-only">Current: </span>
                image: {review.current_image}
              </p>
              <p className="bg-emerald/8 px-3.5 py-2 text-mint">
                <span aria-hidden="true">+ </span>
                <span className="sr-only">Proposed: </span>
                image: {review.proposed_image}
              </p>
            </div>
          </div>
          <dl className="mt-4 grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px] [&>dd]:text-right [&>dd]:[overflow-wrap:anywhere] [&>dt]:text-faint">
            <dt>Stack</dt>
            <dd className="font-mono text-xs">{review.stack}</dd>
            <dt>Service</dt>
            <dd className="font-mono text-xs">{review.service}</dd>
            <dt>Reviewed at commit</dt>
            <dd className="font-mono text-xs" title={review.commit_sha}>
              {shortSha(review.commit_sha)}
            </dd>
            <dt>After the commit</dt>
            <dd>{review.has_remote ? 'Published to the remote repository' : 'Stays in the local repository, which has no remote'}</dd>
          </dl>
          <p className="mt-4 text-[12px] text-faint">
            Nodekeep refuses the update if the repository has moved on since this review. Applying asks for your passkey first.
          </p>
        </>
      )}
      {job.request && <StepUpModal key={job.request.id} request={job.request} />}
    </Drawer>
  )
}
