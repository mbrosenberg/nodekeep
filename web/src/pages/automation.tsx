import { timestampMs } from '@bufbuild/protobuf/wkt'
import { Link } from '@tanstack/react-router'
import type { Job, ListJobsResponse, Playbook } from '../gen/nodekeep/v1/automation_pb'
import { type Run, SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { count, when } from '../ui/format'
import { LiveState, RunLink } from '../ui/live'
import { Empty, EntryPage, Item, Line, Load, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { runStatuses } from '../ui/run-status'
import { Took } from './took'
import { useJobs, usePlaybooks } from './use-automation'

export function JobsPage() {
  const jobs = useJobs()
  return (
    <EntryPage entry="automation" tab="Jobs" actions={<ButtonLink word="Add job" to="/automation/job" />}>
      <Load from={jobs}>
        {(data) => (
          <>
            <NextDay data={data} now={jobs.dataUpdatedAt} />
            <JobTable jobs={data.jobs} />
          </>
        )}
      </Load>
    </EntryPage>
  )
}

const hour = 3_600_000
/** How much of a day the name of a job needs. */
const nameWidth = 4 * hour

/** Shows when the jobs start in the next 24 hours, in the time of the node. */
function NextDay({ data, now }: { data: ListJobsResponse; now: number }) {
  const clock = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', timeZone: data.timeZone || undefined })
  const starts = data.jobs
    // What starts all the time would cover the rest. The table says how often it does.
    .filter((job) => job.starts.length <= 6)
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
        <Empty>Nothing starts by itself.</Empty>
      ) : (
        <>
          <div className="plate px-6 pt-4 pb-3 max-md:hidden">
            <ol className="relative" style={{ height: `${lines.length * 22 + 14}px` }}>
              {placed.map((start) => (
                <li key={`${start.title} ${start.at}`} className="absolute bottom-0" style={{ left: left(start.at) }}>
                  <span aria-hidden="true" className="border-rule-1 absolute bottom-0 left-0 border-l" style={{ height: `${start.line * 22 + 14}px` }} />
                  <span aria-hidden="true" className="bg-bone-1 absolute -bottom-[3px] -left-[3px] size-[7px] rounded-xs" />
                  <span className={`bg-ground-0 absolute z-10 pr-1 whitespace-nowrap ${start.late ? 'right-0' : 'left-0'}`} style={{ bottom: `${start.line * 22 + 12}px` }}>
                    {start.title} <span className="text-bone-3">{clock.format(start.at)}</span>
                  </span>
                </li>
              ))}
            </ol>
            <div aria-hidden="true" className="border-rule-1 border-t" />
            <div aria-hidden="true" className="text-bone-3 relative mt-2 h-5 type-small">
              <span className="absolute left-0">Now</span>
              {[6, 12, 18].map((offset) => (
                <span key={offset} className="absolute -translate-x-1/2" style={{ left: left(now + offset * hour) }}>
                  {clock.format(now + offset * hour)}
                </span>
              ))}
              <span className="absolute right-0">{clock.format(now)}</span>
            </div>
          </div>
          <ol data-rows className="rows md:hidden">
            {starts.map((start) => (
              <li key={`${start.title} ${start.at}`} className="flex gap-4 py-2.5">
                <span className="text-bone-3">{clock.format(start.at)}</span>
                {start.title}
              </li>
            ))}
          </ol>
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
                {job.problem && <Line mark="look" className="mt-1 max-w-72">{job.problem}</Line>}
              </>
            ),
          },
          { title: 'Starts', cell: (job) => (job.settings?.on ? job.scheduleText : <Status mark="off">Off</Status>) },
          { title: 'Does', rank: 3, cell: (job) => <span>{job.does}</span> },
          { title: 'Last run', cell: (job) => <LiveState about={{ kind: SubjectKind.JOB, name: job.name }}><LastRun run={job.lastRun} /></LiveState> },
          { title: 'Took', rank: 3, cell: (job) => job.lastRun && <Took from={job.lastRun.startTime} to={job.lastRun.endTime} /> },
          { title: '', cell: (job) => <Actions about={{ kind: SubjectKind.JOB, name: job.name }}><ChangeButton word="Run" subject={job.settings?.title ?? job.name} change={{ case: 'runJob', value: { name: job.name } }} /></Actions> },
        ]}
      />
    </Section>
  )
}

export function LastRun({ run }: { run: Run | undefined }) {
  if (!run?.startTime) return <span className="text-bone-3">Never</span>
  const status = runStatuses[run.status]
  return (
    <RunLink id={run.id} className="hover:underline">
      <Status mark={status.mark}>{`${status.text} ${when(run.startTime)}`}</Status>
    </RunLink>
  )
}

export function PlaybooksPage() {
  return (
    <EntryPage entry="automation" tab="Playbooks" actions={<ButtonLink word="Add playbook" to="/automation/playbook" />}>
      <Section title="Comes with Nodekeep">
        <Item title="Hardening" action={<ButtonLink word="Open" label="Open the hardening" to="/security/hardening" />}>
          Protects Debian, SSH, and Docker after the CIS Benchmark. You choose rule by rule what to set.
        </Item>
      </Section>
      <Section title="Yours" note="Written for Ansible">
        <Load from={usePlaybooks()}>{({ playbooks }) => <PlaybookTable playbooks={playbooks} />}</Load>
      </Section>
    </EntryPage>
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
              <span className="second-line">{playbook.description || count(playbook.taskCount, 'task')}</span>
            </>
          ),
        },
        { title: 'From', rank: 3, cell: (playbook) => (playbook.source ? `${playbook.source.repository} ${playbook.source.ref}` : 'Written here') },
        { title: 'Runs with', rank: 3, cell: (playbook) => playbook.jobs.join(', ') || <span className="text-bone-3">No job</span> },
        { title: 'State', stack: 'side', cell: (playbook) => <LiveState about={{ kind: SubjectKind.PLAYBOOK, name: playbook.name }}><PlaybookState playbook={playbook} /></LiveState> },
        { title: 'Last run', rank: 3, cell: (playbook) => <LastRun run={playbook.lastRun} /> },
        {
          title: '',
          cell: ({ name, check }) => (
            <Actions about={{ kind: SubjectKind.PLAYBOOK, name }} of={name} more={check && <ChangeButton word="Check" subject={name} change={{ case: 'checkPlaybook', value: { name } }} />}>
              {check ? <ChangeButton word="Run" subject={name} change={{ case: 'runPlaybook', value: { name } }} /> : <ChangeButton word="Check" subject={name} change={{ case: 'checkPlaybook', value: { name } }} />}
            </Actions>
          ),
        },
      ]}
    />
  )
}

export function PlaybookState({ playbook: { check } }: { playbook: Playbook }) {
  if (!check) return <Status mark="look">Not checked</Status>
  if (check.inPlace || check.changeCount === 0) return <Status mark="good">In place</Status>
  return <Status mark="look">{count(check.changeCount, 'change')} waiting</Status>
}
