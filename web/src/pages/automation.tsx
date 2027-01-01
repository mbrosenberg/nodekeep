import type { Job, ListJobsResponse, Playbook } from '../gen/nodekeep/v1/automation_pb'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { type About, useRunAbout } from '../runs'
import { Actions, ButtonLink, ChangeButton, RetryButton } from '../ui/action'
import { count } from '../ui/format'
import { type NodeTime, nodeTime } from '../ui/node-time'
import { EntryPage, Load } from '../ui/parts'
import { Table } from '../ui/table'
import { NameLink } from '../ui/table-parts'
import { TimeHead, TimeLane } from '../ui/time-lane'
import { lookedOf, marksOf, nextOf, originOf, runsText, textOfMarks } from './automation-texts'
import { JobMenu, RemoveJob } from './job-buttons'
import { LastResult, Origin } from './last-result'
import { useAutomationCounts, useJobs, usePlaybooks } from './use-automation'
import { useSession } from './use-session'

/** What Nodekeep does by itself, and when. */
export function JobsPage() {
  const jobs = useJobs()
  const node = useSession().data?.node?.name
  const counts = useAutomationCounts()
  const { data } = jobs
  return (
    <EntryPage entry="automation" tab="Jobs" counts={counts} actions={<ButtonLink word="Add job" to="/automation/add-job" />} text={data && `${count(data.jobs.length, 'job')}. ${runsText(data.jobs)} Times are those of ${node ? `${node}, ` : ''}${data.timeZone}.`}>
      <Load from={jobs}>{(data) => <JobTable data={data} now={jobs.dataUpdatedAt} />}</Load>
    </EntryPage>
  )
}

const day = 86_400_000
const aboutJob = ({ name }: Job): About => ({ kind: SubjectKind.JOB, name })
const titleOf = ({ name, settings }: Job) => settings?.title || name

/** The time of a job from a day ago until tomorrow, in the line of its name. */
function JobLane({ job, now, time }: { job: Job; now: number; time: NodeTime }) {
  const running = useRunAbout(aboutJob(job)) !== undefined
  const marks = marksOf(job, now)
  const next = nextOf(job, time)
  return <TimeLane from={now - day} to={now + day} now={now} time={time} running={running} marks={marks} label={`${running ? 'Runs now. ' : ''}${textOfMarks(marks, time)}${marks.some(({ kind }) => kind === 'planned') || !next ? '' : ` It is ${next}.`}`} end={marks.some(({ kind }) => kind === 'planned') ? undefined : next} />
}

function JobTable({ data: { jobs, timeZone }, now }: { data: ListJobsResponse; now: number }) {
  const time = nodeTime(timeZone)
  const playbooks = usePlaybooks().data?.playbooks ?? []
  const playbookOf = ({ settings }: Job): Playbook | undefined => playbooks.find(({ name }) => name === settings?.playbook)
  const own = jobs.filter(({ builtIn }) => !builtIn)
  return (
    <Table
      label="Jobs"
      groups={[
        { key: 'nodekeep', title: 'Part of Nodekeep', note: 'They look and back up, and change nothing.', rows: jobs.filter(({ builtIn }) => builtIn) },
        { key: 'own', title: 'Yours', note: own.length === 0 ? 'None yet. A job can update an app in the night, for example, or run a playbook from GitHub.' : undefined, rows: own },
      ]}
      rowKey={({ name }) => name}
      empty="There is no job."
      columns={[
        {
          title: 'Job',
          width: 264,
          cell: (job) => {
            const playbook = playbookOf(job)
            const next = nextOf(job, time)
            return (
              <>
                <NameLink to="/automation/job" search={{ name: job.name }}>
                  {titleOf(job)}
                </NameLink>
                <span className="second-line">
                  {job.scheduleText}
                  {next && <span className="@min-[960px]:hidden"> · {next}</span>}
                </span>
                {playbook && <Origin origin={originOf(playbook)} />}
              </>
            )
          },
        },
        {
          title: 'The last 24 hours, and the next',
          head: <TimeHead from={now - day} to={now + day} now={now} time={time} />,
          line: 0.5,
          rank: 2,
          width: 452,
          cell: (job) => <JobLane job={job} now={now} time={time} />,
        },
        { title: 'Last result', stack: 'line', width: 270, cell: (job) => <LastResult about={aboutJob(job)} run={job.lastRun} looked={lookedOf(job)} time={time} problem={job.problem} /> },
        {
          title: '',
          width: 134,
          cell: (job) => {
            const title = titleOf(job)
            const playbook = playbookOf(job)
            return (
              <Actions about={aboutJob(job)} of={title} more={!job.builtIn && <><JobMenu job={job} /><RemoveJob job={job} /></>}>
                {job.lastRun?.canRetry ? (
                  <RetryButton run={job.lastRun.id} subject={title} />
                ) : job.problem && playbook && !playbook.check ? (
                  <ChangeButton word="Check" subject={title} change={{ case: 'checkPlaybook', value: { name: playbook.name, variables: job.settings?.variables } }} />
                ) : (
                  <ChangeButton word="Run" subject={title} change={{ case: 'runJob', value: { name: job.name } }} />
                )}
              </Actions>
            )
          },
        },
      ]}
    />
  )
}
