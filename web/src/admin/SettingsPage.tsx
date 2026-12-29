import { useState } from 'react'
import { applySelfUpgrade, type SelfUpgrade } from '../api/client'
import { Icon, type IconName } from '../components/Icon'
import { Button, ButtonLink, Card, Disclosure, Empty, ErrorLine, Fact, LinkButton, Notice, Pill, Version } from '../components/ui'
import { useAccount } from '../lib/account'
import { useProtectedJob, useSync } from '../lib/actions'
import { platformServices } from '../lib/containers'
import { ago, dayAndTime, dayOnly, webAddress } from '../lib/format'
import { driftStatus, shortSha, syncStatus } from '../lib/git'
import { useLive } from '../lib/live'
import { useSelfUpgrade } from '../lib/maintenance'
import { useStepUpFailed } from '../lib/stepUp'
import { useRun } from '../lib/useRun'
import { JobProgress } from './JobProgress'
import { Page } from './Page'
import { RunDrawer, RunPill } from './RunView'
import { StepUpBadge } from './StepUpBadge'
import { StepUpModal } from './StepUpModal'

/** Lines of the release notes that are visible before anybody asks for the rest. */
const PREVIEW_LINES = 8

/**
 * The release notes as text. They come from another host, so nothing in them is
 * interpreted: no markup, no links, no images. Only the signs of headings and
 * list items are replaced, which reads better.
 */
function ReleaseNotes({ notes }: { notes: string }) {
  const [all, setAll] = useState(false)
  const lines = notes.split('\n').map((line) => line.trimEnd())
  while (lines.length > 0 && lines.at(-1) === '') lines.pop()
  const shown = all ? lines : lines.slice(0, PREVIEW_LINES)
  return (
    <div aria-label="Release notes" role="group" className="rounded-lg border border-line bg-rail/60 px-3.5 py-3">
      <h3 className="section-label mb-2">Release notes</h3>
      <div className="text-[13px] leading-[1.6] text-slate-300 [overflow-wrap:anywhere]">
        {shown.map((line, index) => {
          const heading = /^#{1,6}\s+(.*)$/.exec(line)
          const item = /^\s*[-*]\s+(.*)$/.exec(line)
          if (heading) return <p key={index} className="mt-2 font-semibold text-ink first:mt-0">{heading[1]}</p>
          if (item) return <p key={index} className="relative pl-4 before:absolute before:left-1 before:text-faint before:content-['•']">{item[1]}</p>
          return line === '' ? <div key={index} className="h-2" /> : <p key={index}>{line}</p>
        })}
      </div>
      {lines.length > PREVIEW_LINES && (
        <button type="button" aria-expanded={all} onClick={() => setAll(!all)} className="mt-2 touch-target text-[12.5px] font-medium text-mint hover:underline">
          {all ? 'Show less' : `Show all ${lines.length} lines`}
        </button>
      )}
    </div>
  )
}

function Assurance({ icon, title, children }: { icon: IconName; title: string; children: string }) {
  return (
    <li className="flex min-w-0 items-start gap-2.5">
      <Icon name={icon} className="mt-0.5 size-[15px] shrink-0 text-mint" />
      <span className="min-w-0 text-[12.5px] text-muted">
        <b className="block font-medium text-ink">{title}</b>
        {children}
      </span>
    </li>
  )
}

function LastUpgrade({ upgrade }: { upgrade: NonNullable<SelfUpgrade['last_upgrade']> }) {
  const tone = upgrade.status === 'failed' ? 'fail' : upgrade.status === 'running' ? 'info' : 'ok'
  const label = { running: 'In progress', succeeded: 'Succeeded', failed: 'Rolled back' }[upgrade.status]
  return (
    <p aria-label="Last upgrade" role="group" className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5 text-[12.5px] text-faint">
      <span>Last upgrade</span>
      <span className="font-mono text-[12px] text-muted">
        {upgrade.previous_version || 'unknown'} → {upgrade.target_version}
      </span>
      <Pill tone={tone}>{label}</Pill>
      <span>
        <time dateTime={upgrade.finished_at ?? upgrade.started_at}>{dayAndTime(upgrade.finished_at ?? upgrade.started_at)}</time> · {upgrade.actor}
      </span>
      {upgrade.message && upgrade.status === 'failed' && <span className="basis-full text-rose [overflow-wrap:anywhere]">{upgrade.message}</span>}
    </p>
  )
}

/**
 * The installed version of Nodekeep next to the latest release, and the upgrade
 * to it after a step-up. The upgrade is a run like any other, until it restarts
 * Nodekeep: then the page reconnects and shows what the host has recorded.
 */
function SelfUpgradeCard() {
  const { data: upgrade, error } = useSelfUpgrade()
  const job = useProtectedJob('self.upgrade')
  const [failed, forgetFailure] = useStepUpFailed()
  const latest = upgrade?.latest_version
  const available = upgrade?.update_available === true && typeof latest === 'string'
  // Without a release to compare with, nobody knows whether the installed version is the latest.
  const known = typeof latest === 'string'
  const releasePage = upgrade && webAddress(upgrade.release_url)
  return (
    <section aria-label="Nodekeep upgrade" className="min-w-0 rounded-xl border border-line bg-surface">
      <div className="flex flex-col gap-4 p-4 lg:p-6">
        <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
          <h2 className="text-[13px] font-semibold">Nodekeep</h2>
          <span className="text-[13px] text-muted">Self-upgrade</span>
          <span className="ml-auto flex flex-wrap items-center gap-2">
            <StepUpBadge validUntil={job.validUntil} />
          </span>
        </div>
        {failed && <Notice tone="fail">Your identity was not confirmed, so Nodekeep was not upgraded.</Notice>}
        {error && <ErrorLine>{error}</ErrorLine>}
        {!upgrade && !error && <Empty>Loading the releases…</Empty>}
        {upgrade && (
          <>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
              <div className="min-w-0 flex-1 basis-60">
                <p className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[21px] leading-7 font-semibold tracking-[-0.022em]">
                  {available ? `${latest} is available` : !upgrade.current_version ? 'Development build' : known ? `${upgrade.current_version} is up to date` : 'The latest release is not known'}
                  {available && upgrade.current_version && <Version from={upgrade.current_version} to={latest} />}
                </p>
                <p className="mt-1 text-[12.5px] text-faint">
                  {upgrade.current_version ? `Running ${upgrade.current_version}` : 'This build has no version'}
                  {available && upgrade.published_at && (
                    <>
                      {' '}
                      · released <time dateTime={upgrade.published_at}>{dayOnly(upgrade.published_at)}</time>
                    </>
                  )}
                  {upgrade.checked_at && (
                    <>
                      {' '}
                      · checked <time dateTime={upgrade.checked_at}>{ago(upgrade.checked_at)}</time>
                    </>
                  )}
                </p>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {releasePage && (
                  <ButtonLink href={releasePage} target="_blank" rel="noopener noreferrer" icon="external" aria-label="Release page (opens in a new tab)">
                    Release page
                  </ButtonLink>
                )}
                {available && (
                  <Button
                    kind="primary"
                    icon="lock"
                    disabled={job.busy || upgrade.status !== 'ready'}
                    onClick={() => {
                      forgetFailure()
                      void job.start(() => applySelfUpgrade(latest))
                    }}
                  >
                    {job.busy ? 'Upgrading…' : 'Upgrade now'}
                  </Button>
                )}
              </div>
            </div>
            {upgrade.message && <Notice tone="warn">{upgrade.message}</Notice>}
            {available && upgrade.release_notes && <ReleaseNotes notes={upgrade.release_notes} />}
            {available && (
              <ul aria-label="How the upgrade is protected" className="grid gap-x-6 gap-y-3 sm:grid-cols-3">
                <Assurance icon="shield" title="SHA-256 verified">
                  The host compares the checksum of the download before it installs anything.
                </Assurance>
                <Assurance icon="restart" title="Automatic rollback">
                  The installed version is kept, and restored if the new one does not become healthy.
                </Assurance>
                <Assurance icon="clock" title="About a minute away">
                  Nodekeep restarts. Applications keep running, and this page reconnects.
                </Assurance>
              </ul>
            )}
            {upgrade.last_upgrade && <LastUpgrade upgrade={upgrade.last_upgrade} />}
          </>
        )}
      </div>
      <div className="border-t border-line/70 p-4 empty:hidden lg:px-6">
        <JobProgress job={job} />
      </div>
      {job.request && <StepUpModal key={job.request.id} request={job.request} />}
    </section>
  )
}

function SyncRun({ id }: { id: string }) {
  const { run } = useRun(id)
  const [open, setOpen] = useState(false)
  if (!run) return null
  return (
    <>
      <div role="status" className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5 px-4 py-3 text-[12.5px] text-muted lg:px-5">
        <RunPill status={run.status} />
        <span className="min-w-0 [overflow-wrap:anywhere]">{run.summary || run.title}</span>
        <button type="button" onClick={() => setOpen(true)} className="touch-target font-semibold text-mint hover:underline">
          View run #{run.id}
        </button>
      </div>
      {open && <RunDrawer id={run.id} onClose={() => setOpen(false)} />}
    </>
  )
}

/** The repository that holds the desired state, and the sync with it. */
function RepositoryCard() {
  const { git, gitError } = useLive()
  const sync = useSync()
  const configured = git !== undefined && git.sync_state !== 'not_configured'
  const status = git && syncStatus(git)
  const drift = git && driftStatus(git.drift_count)
  return (
    <Card
      title="Configuration repository"
      note="The desired state in Git"
      actions={
        configured && (
          <>
            {status && status.tone !== 'ok' && <Pill tone={status.tone}>{status.label}</Pill>}
            {drift && drift.tone !== 'ok' && <Pill tone={drift.tone}>{drift.label}</Pill>}
            <Button icon="sync" disabled={sync.syncing} onClick={() => void sync.sync()}>
              {sync.syncing ? 'Syncing…' : 'Sync Git'}
            </Button>
          </>
        )
      }
    >
      {gitError && !git && <ErrorLine>{gitError}</ErrorLine>}
      {!git && !gitError && <Empty>Loading the repository…</Empty>}
      {git?.sync_state === 'not_configured' && (
        <p className="px-4 py-5 text-[13px] text-muted lg:px-5">
          No configuration repository is set up. Start nodekeep-agent with <code className="font-mono text-ink">--config-repo</code> to compare and apply stacks.
        </p>
      )}
      {git && configured && (
        <dl>
          <Fact name="Repository">
            <span className="font-mono text-xs">{git.repository}</span>
          </Fact>
          <Fact name="Branch">
            <span className="font-mono text-xs">{git.branch}</span>
          </Fact>
          {git.commit && (
            <Fact name="Commit">
              <span className="font-mono text-xs text-mint" title={git.commit.sha}>
                {shortSha(git.commit.sha)}
              </span>{' '}
              <span className="text-muted">{git.commit.message}</span>
            </Fact>
          )}
          <Fact name="Synced">{git.synced_at ? <time dateTime={git.synced_at}>{dayAndTime(git.synced_at)}</time> : 'Not since the agent was started'}</Fact>
        </dl>
      )}
      {git?.message && <p className="px-4 py-3 text-[12.5px] text-rose [overflow-wrap:anywhere] lg:px-5">{git.message}</p>}
      {sync.failure && <ErrorLine>{sync.failure}</ErrorLine>}
      {sync.runId && <SyncRun id={sync.runId} />}
    </Card>
  )
}

/** The web interfaces of the platform services, which the launcher configuration names. */
function AdminLinks() {
  const links = useAccount().launcher?.adminLinks ?? {}
  const services = platformServices.flatMap(({ id, name, role }) => {
    const href = Object.hasOwn(links, id) ? webAddress(links[id]) : undefined
    return href ? [{ id, name, role, href }] : []
  })
  return (
    <Card title="Admin interfaces" note="Each opens in a new tab and has a sign-in of its own">
      {services.length === 0 ? (
        <Empty>The launcher configuration names no admin interfaces.</Empty>
      ) : (
        <ul aria-label="Admin interfaces" className="grid gap-px sm:grid-cols-2 xl:grid-cols-3">
          {services.map(({ id, name, role, href }) => (
            <li key={id} className="min-w-0">
              <a
                href={href}
                target="_blank"
                rel="noopener noreferrer"
                aria-label={`${name} (opens in a new tab)`}
                className="flex min-h-[56px] items-center gap-3 px-4 py-3 -outline-offset-2 hover:bg-raised/60 lg:px-5"
              >
                <span className="min-w-0 flex-1">
                  <b className="block truncate text-[13.5px] font-semibold">{name}</b>
                  <span className="block truncate text-[12px] text-faint">{role}</span>
                </span>
                <Icon name="external" className="size-[14px] shrink-0 text-faint" />
              </a>
            </li>
          ))}
        </ul>
      )}
    </Card>
  )
}

function InstanceFacts() {
  const instance = useAccount().launcher?.instance
  if (!instance) return null
  const facts = [
    ['Base domain', instance.baseDomain],
    ['Admin group', instance.adminGroup],
    ['Host', instance.hostname],
    ['Operating system', instance.os],
  ].filter((fact): fact is [string, string] => Boolean(fact[1]))
  return (
    <Disclosure title="This installation" summary={instance.baseDomain} tone="muted">
      <dl>
        {facts.map(([name, value]) => (
          <Fact key={name} name={name}>
            <span className="font-mono text-xs">{value}</span>
          </Fact>
        ))}
      </dl>
    </Disclosure>
  )
}

/** The upgrade of Nodekeep itself, the repository with the desired state, and the ways to the other admin interfaces. */
export function SettingsPage() {
  return (
    <Page
      title="Settings"
      actions={
        <LinkButton href="/">Open the launcher</LinkButton>
      }
    >
      <div className="flex flex-col gap-4">
        <SelfUpgradeCard />
        <RepositoryCard />
        <AdminLinks />
        <InstanceFacts />
      </div>
    </Page>
  )
}
