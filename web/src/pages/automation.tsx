import { timestampMs } from '@bufbuild/protobuf/wkt'
import { Link } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import type { Job, ListJobsResponse, Playbook } from '../gen/nodekeep/v1/automation_pb'
import type { Run } from '../gen/nodekeep/v1/change_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { count, duration, when } from '../ui/format'
import { Load, Page, Section, Status, Table, Tabs } from '../ui/parts'
import { runStatuses } from './run-status'
import { lengthOf, startsOf, useJobs, usePlaybooks } from './use-automation'

function AutomationFrame({ actions, children }: { actions: ReactNode; children: ReactNode }) {
  return (
    <Page title="Automation" actions={actions}>
      <Tabs
        label="Automation"
        tabs={[
          { title: 'Jobs', link: { to: '/automation' } },
          { title: 'Playbooks', link: { to: '/automation/playbooks' } },
        ]}
      />
      {children}
    </Page>
  )
}

export function JobsPage() {
  const jobs = useJobs()
  return (
    <AutomationFrame actions={<ButtonLink word="Add job" to="/automation/job" />}>
      <Load from={jobs}>
        {(data) => (
          <>
            <NextDay data={data} now={jobs.dataUpdatedAt} />
            <JobTable jobs={data.jobs} />
          </>
        )}
      </Load>
    </AutomationFrame>
  )
}

const hour = 3_600_000
/** How much of a day the name of a job needs. */
const nameWidth = 4 * hour

/** Shows when the jobs start in the next 24 hours, in the time of the node. */
function NextDay({ data, now }: { data: ListJobsResponse; now: number }) {
  const clock = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', timeZone: data.timeZone || undefined })
  const starts = data.jobs
    .flatMap((job) => job.starts.map((start) => ({ title: job.settings?.title ?? '', at: timestampMs(start) })))
    .filter((start) => start.at >= now)
    .sort((a, b) => a.at - b.at)
  // Names that would cover each other are in different lines.
  const lines: number[] = []
  const placed = starts.map((start) => {
    // At the end of the day, a name is on the left of its start.
    const late = start.at > now + 24 * hour - nameWidth
    const begin = late ? start.at - nameWidth : start.at
    const free = lines.findIndex((end) => end <= begin)
    const line = free < 0 ? lines.length : free
    lines[line] = begin + nameWidth
    return { ...start, line, late }
  })
  const left = (at: number) => `${Math.min(100, ((at - now) / (24 * hour)) * 100)}%`
  return (
    <Section title="Next 24 hours" note={`Times of ${data.timeZone}`}>
      {starts.length === 0 ? (
        <p className="card text-muted px-4 py-3 font-sans">Nothing starts by itself.</p>
      ) : (
        <>
          <ol className="card px-4 py-2.5 md:hidden">
            {starts.map((start) => (
              <li key={`${start.title} ${start.at}`} className="flex gap-4 py-1">
                <span className="text-muted">{clock.format(start.at)}</span>
                {start.title}
              </li>
            ))}
          </ol>
          <div className="card px-6 pt-4 pb-3 max-md:hidden">
            <ol className="relative" style={{ height: `${lines.length * 22 + 14}px` }}>
              {placed.map((start) => (
                <li key={`${start.title} ${start.at}`} className="absolute bottom-0" style={{ left: left(start.at) }}>
                  <span aria-hidden="true" className="border-line absolute bottom-0 left-0 border-l" style={{ height: `${start.line * 22 + 14}px` }} />
                  <span aria-hidden="true" className="bg-primary absolute -bottom-[5px] -left-[4px] size-[9px] rounded-[3px]" />
                  <span className={`absolute whitespace-nowrap ${start.late ? 'right-0' : 'left-0'}`} style={{ bottom: `${start.line * 22 + 12}px` }}>
                    {start.title} <span className="text-muted">{clock.format(start.at)}</span>
                  </span>
                </li>
              ))}
            </ol>
            <div aria-hidden="true" className="border-line border-t" />
            <div aria-hidden="true" className="text-muted relative mt-2 h-5 text-xs">
              <span className="absolute left-0">Now</span>
              {[6, 12, 18].map((offset) => (
                <span key={offset} className="absolute -translate-x-1/2" style={{ left: left(now + offset * hour) }}>
                  {clock.format(now + offset * hour)}
                </span>
              ))}
              <span className="absolute right-0">{clock.format(now)}</span>
            </div>
          </div>
        </>
      )}
    </Section>
  )
}

function JobTable({ jobs }: { jobs: Job[] }) {
  return (
    <Section title="Jobs" note={`The first ${jobs.filter((job) => job.builtIn).length} come with Nodekeep. They look and back up, and change nothing.`}>
      <Table
        label="Jobs"
        rows={jobs}
        rowKey={(job) => job.name}
        empty="There is no job."
        columns={[
          {
            title: 'Job',
            cell: (job) => (
              <>
                <Link to="/automation/job" search={{ name: job.name }} className="link">
                  {job.settings?.title}
                </Link>
                {job.problem && <span className="text-high block max-w-72 font-sans">{job.problem}</span>}
              </>
            ),
          },
          { title: 'Starts', cell: (job) => (job.settings?.on ? startsOf(job.settings.schedule) : <Status tone="muted">Off</Status>) },
          { title: 'Does', wide: true, cell: (job) => <span className="font-sans">{job.does}</span> },
          { title: 'Last run', cell: (job) => <LastRun run={job.lastRun} /> },
          {
            title: 'Took',
            wide: true,
            cell: (job) => {
              const length = lengthOf(job.lastRun)
              return length === undefined ? '' : duration(length)
            },
          },
          { title: '', cell: (job) => <Actions><ChangeButton word="Run" subject={job.settings?.title ?? job.name} change={{ case: 'runJob', value: { name: job.name } }} /></Actions> },
        ]}
      />
    </Section>
  )
}

export function LastRun({ run }: { run: Run | undefined }) {
  if (!run?.startTime) return <span className="text-muted">Never</span>
  const status = runStatuses[run.status]
  return (
    <Link to="/runs/$id" params={{ id: run.id }} className="hover:underline">
      <Status tone={status.tone}>{`${status.text} ${when(run.startTime)}`}</Status>
    </Link>
  )
}

export function PlaybooksPage() {
  return (
    <AutomationFrame actions={<ButtonLink word="Add playbook" to="/automation/playbook" />}>
      <Section title="Comes with Nodekeep">
        <div className="card flex flex-wrap items-center gap-x-6 gap-y-3 px-4 py-3">
          <div className="min-w-0 flex-1 basis-72">
            Hardening
            <span className="text-muted block font-sans">Protects Debian, SSH, and Docker after the CIS Benchmark. You choose rule by rule what to set.</span>
          </div>
          <ButtonLink word="Open" label="Open the hardening" to="/security/hardening" />
        </div>
      </Section>
      <Section title="Yours" note="Written for Ansible">
        <Load from={usePlaybooks()}>{({ playbooks }) => <PlaybookTable playbooks={playbooks} />}</Load>
      </Section>
    </AutomationFrame>
  )
}

function PlaybookTable({ playbooks }: { playbooks: Playbook[] }) {
  return (
    <Table
      label="Playbooks"
      rows={playbooks}
      rowKey={(playbook) => playbook.name}
      empty="There is no playbook yet. One can update several apps in the right order, for example, or set up something on this node."
      columns={[
        {
          title: 'Playbook',
          cell: (playbook) => (
            <>
              <Link to="/automation/playbook" search={{ name: playbook.name }} className="link">
                {playbook.name}
              </Link>
              <span className="text-muted block font-sans">{playbook.description || count(playbook.taskCount, 'task')}</span>
            </>
          ),
        },
        { title: 'From', wide: true, cell: (playbook) => (playbook.source ? `${playbook.source.repository} ${playbook.source.ref}` : 'Written here') },
        { title: 'Runs with', wide: true, cell: (playbook) => playbook.jobs.join(', ') || <span className="text-muted">No job</span> },
        { title: 'State', cell: (playbook) => <PlaybookState playbook={playbook} /> },
        { title: 'Last run', wide: true, cell: (playbook) => <LastRun run={playbook.lastRun} /> },
        {
          title: '',
          cell: ({ name, check }) => (
            <Actions>
              <ChangeButton word="Check" subject={name} quiet change={{ case: 'checkPlaybook', value: { name } }} />
              {check && <ChangeButton word="Run" subject={name} change={{ case: 'runPlaybook', value: { name } }} />}
            </Actions>
          ),
        },
      ]}
    />
  )
}

export function PlaybookState({ playbook: { check } }: { playbook: Playbook }) {
  if (!check) return <Status tone="medium">Not checked</Status>
  if (check.inPlace || check.changeCount === 0) return <Status tone="good">In place</Status>
  return <Status tone="high">{count(check.changeCount, 'change')} waiting</Status>
}
