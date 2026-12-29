import { useState } from 'react'
import { applyUpdates, type PackageUpdate, type UpdatesStatus } from '../api/client'
import { Drawer } from '../components/Drawer'
import { Button, Empty, ErrorLine, Headline, Message, Pill } from '../components/ui'
import { useProtectedJob } from '../lib/actions'
import { ago, count } from '../lib/format'
import { useUpdates } from '../lib/maintenance'
import type { Tone } from '../lib/tones'
import { JobProgress } from './JobProgress'
import { StepUpBadge } from './StepUpBadge'
import { StepUpModal } from './StepUpModal'

/** Packages that the card shows before anybody opens the review. */
const PREVIEW = 3

function headline(updates: UpdatesStatus): { tone: Tone; text: string } {
  if (updates.last_checked_at === null) return { tone: 'muted', text: updates.status === 'unavailable' ? 'Updates are not available' : 'Not checked yet' }
  if (updates.total_count === 0) return { tone: 'ok', text: 'Up to date' }
  if (updates.security_count > 0) return { tone: 'warn', text: `${count(updates.security_count, 'security update')} pending` }
  return { tone: 'info', text: `${count(updates.total_count, 'update')} pending` }
}

function PackageLine({ update }: { update: PackageUpdate }) {
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line/60 py-2.5 font-mono text-[12.5px] last:border-b-0">
      <b className="min-w-0 basis-32 font-medium [overflow-wrap:anywhere]">{update.package}</b>
      <span className="min-w-0 flex-1 basis-40 text-muted [overflow-wrap:anywhere]">
        {update.current_version}{' '}
        <span aria-hidden="true" className="text-faint">
          →
        </span>
        <span className="sr-only">to</span> <span className="text-slate-200">{update.candidate_version}</span>
      </span>
      {update.security && (
        <span className="rounded-[5px] bg-amber/10 px-1.5 py-1 font-sans text-[11px] leading-none font-medium text-gold">Security</span>
      )}
    </li>
  )
}

function Schedule({ children }: { children: string }) {
  return children || <span className="text-faint">Not configured</span>
}

interface ReviewProps {
  updates: UpdatesStatus
  busy: boolean
  onApply: () => void
  onClose: () => void
}

/** What an apply would install, before anything changes. */
function PatchReview({ updates, busy, onApply, onClose }: ReviewProps) {
  const { total_count: total, security_count: security, held_back_count: heldBack, schedule } = updates
  return (
    <Drawer
      title="Review host updates"
      subtitle="apt"
      status={updates.reboot_required && <Pill tone="warn">Reboot required</Pill>}
      onClose={onClose}
      footer={
        <>
          <p className="min-w-0 flex-1 basis-40 text-[12px] text-faint">Nothing changes until you apply. Nodekeep never reboots the host.</p>
          <Button onClick={onClose}>Cancel</Button>
          <Button kind="primary" icon="lock" disabled={busy} onClick={onApply}>
            {total === 0 ? 'Download lists & apply' : `Apply ${count(total, 'update')}`}
          </Button>
        </>
      }
    >
      <p className="mb-4 text-[13px] text-muted">
        {total === 0
          ? 'The package lists that the host downloaded last offer no updates. Applying downloads them again, and installs what they offer then, which can restart services.'
          : `This is what apt would install: ${count(total, 'update')}, ${security} for security. Applying downloads the package lists first and can restart services.`}
      </p>
      {heldBack > 0 && (
        <p className="mb-4 text-[12.5px] text-faint">
          Nodekeep does not install {count(heldBack, 'more update')}: on hold, or other packages would have to be added or removed.
        </p>
      )}
      {updates.updates.length === 0 ? (
        <Empty>No updates are pending.</Empty>
      ) : (
        <ul aria-label="Pending updates" className="rounded-xl border border-line bg-surface px-3.5">
          {updates.updates.map((update) => (
            <PackageLine key={update.package} update={update} />
          ))}
        </ul>
      )}
      <h3 className="section-label mt-5 mb-2">Schedule of the host</h3>
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px] [&>dd]:text-right [&>dt]:text-faint">
        <dt>Updates</dt>
        <dd>
          <Schedule>{schedule.updates}</Schedule>
        </dd>
        <dt>Reboots</dt>
        <dd>
          <Schedule>{schedule.reboot}</Schedule>
        </dd>
      </dl>
    </Drawer>
  )
}

/**
 * The pending updates of the operating system, apart from the images of the
 * containers: a review of what apt would install, then the apply after a
 * step-up, as a run. onApply is called when the user asks to apply.
 */
export function HostUpdatesCard({ onApply }: { onApply?: () => void }) {
  const { data: updates, error } = useUpdates()
  const job = useProtectedJob('updates.apply')
  const [reviewing, setReviewing] = useState(false)
  const usable = updates !== undefined && updates.status !== 'unavailable'
  const state = updates && headline(updates)
  const more = updates ? updates.updates.length - PREVIEW : 0
  return (
    <section aria-label="Host OS updates" className="flex min-w-0 flex-col rounded-xl border border-line bg-surface">
      <div className="flex flex-1 flex-col p-4 lg:p-6">
        <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
          <h2 className="text-[13px] font-semibold">Host OS updates</h2>
          <span className="text-[13px] text-muted">apt · separate from container images</span>
          <span className="ml-auto flex flex-wrap items-center gap-2">
            {updates?.reboot_required && <Pill tone="warn">Reboot required</Pill>}
            <StepUpBadge validUntil={job.validUntil} />
          </span>
        </div>
        {error && <ErrorLine>{error}</ErrorLine>}
        {!updates && !error && <Empty>Loading updates…</Empty>}
        {state && updates && (
          <>
            <Headline tone={state.tone}>{state.text}</Headline>
            <p className="mt-1 text-[12.5px] text-faint">
              {updates.last_checked_at === null ? 'Nodekeep has not checked for updates yet.' : (
                <>
                  {count(updates.total_count, 'update')} in total · checked <time dateTime={updates.last_checked_at}>{ago(updates.last_checked_at)}</time>
                </>
              )}
            </p>
            {updates.message && (
              <div className="mt-3 overflow-hidden rounded-lg border border-amber/30">
                <Message>{updates.message}</Message>
              </div>
            )}
            {updates.updates.length > 0 && (
              <ul aria-label="Pending updates" className="mt-3">
                {updates.updates.slice(0, PREVIEW).map((update) => (
                  <PackageLine key={update.package} update={update} />
                ))}
              </ul>
            )}
            {more > 0 && <p className="mt-1.5 text-[12.5px] text-faint">and {more} more</p>}
            <div className="mt-auto flex flex-wrap gap-2.5 pt-5">
              {/* Without pending updates, an apply still downloads the package lists again, which is the only way to learn of newer ones from here. */}
              <Button kind={updates.security_count > 0 ? 'mint' : 'secondary'} icon="key" disabled={!usable || job.busy} onClick={() => setReviewing(true)}>
                {job.busy ? 'Patching…' : 'Review & patch host'}
              </Button>
            </div>
          </>
        )}
      </div>
      <div className="border-t border-line/70 empty:hidden">
        <JobProgress job={job} />
      </div>
      {reviewing && updates && (
        <PatchReview
          updates={updates}
          busy={job.busy}
          onClose={() => setReviewing(false)}
          onApply={() => {
            setReviewing(false)
            onApply?.()
            void job.start(applyUpdates)
          }}
        />
      )}
      {job.request && <StepUpModal key={job.request.id} request={job.request} />}
    </section>
  )
}
