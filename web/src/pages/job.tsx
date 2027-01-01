import { Outlet, useSearch } from '@tanstack/react-router'
import type { Job } from '../gen/nodekeep/v1/automation_pb'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { ButtonLink, ChangeButton, RetryButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { SelectField, TextField } from '../ui/form'
import { Halves } from '../ui/halves'
import { Menu } from '../ui/menu'
import { type NodeTime, nodeTime } from '../ui/node-time'
import { PanelForm } from '../ui/panel-form'
import { Empty, Line, Load, Note, Page, Section } from '../ui/parts'
import { useForm } from '../ui/propose'
import { RunLink } from '../ui/live'
import { lookedOf, nameOfPlaybook, originOf } from './automation-texts'
import { PowerOfJob, RemoveJob } from './job-buttons'
import { draftOf, scheduleOf } from './job-draft'
import { Origin, PlaybookLink } from './last-result'
import { outcomeOf, outcomeOfLook } from './run-end'
import { RunResults } from './run-results'
import { TaskList } from './task-list'
import { shownRuns, useJobs, usePlaybooks, useRunsOfJob } from './use-automation'
import { useChosenPlaybook } from './use-chosen-playbook'
import { usePlaybook } from './use-playbook'
import { useWorkloads } from './use-workloads'
import { Values } from './values'
import { VariableFields } from './variable-fields'
import { valuesFor } from './variable-values'
import { WhatItDoes } from './what-it-does'
import { WhenFields } from './when-fields'

const path = [{ title: 'Automation', link: { to: '/automation' } as const }]

export function JobPage() {
  const { name = '' } = useSearch({ from: '/automation/job' })
  return (
    <>
      <Load from={useJobs()}>
        {({ jobs, timeZone }) => {
          const job = jobs.find((job) => job.name === name)
          return job ? <JobView job={job} time={nodeTime(timeZone)} /> : <Page title="Job" path={path}><Empty>There is no such job.</Empty></Page>
        }}
      </Load>
      <Outlet />
    </>
  )
}

/** How the last run has ended, in a line. */
function State({ job, time }: { job: Job; time: NodeTime }) {
  const { lastRun: run } = job
  const looked = lookedOf(job)
  if (looked?.time) {
    const { mark, title, reason } = outcomeOfLook(looked)
    return <Line mark={mark}>{`${title}${title.endsWith('.') ? ' Looked' : ''} ${time.when(looked.time)}. ${reason ?? ''}`}</Line>
  }
  if (!run?.startTime) return <span className="text-bone-3">It never ran.</span>
  const { mark, title, reason, back } = outcomeOf(run)
  return (
    <Line mark={mark}>
      <RunLink id={run.id} className="text-bone-1 font-medium hover:underline">
        {reason ? `${title.replace('Failed', `Failed ${time.when(run.startTime)}`)}.` : `${title}.`}
      </RunLink>{' '}
      <span className="text-bone-2">{reason ? back : `${time.when(run.startTime).replace(/^./, (letter) => letter.toUpperCase())}.`}</span>
    </Line>
  )
}

function JobView({ job, time }: { job: Job; time: NodeTime }) {
  const { name, settings, builtIn, lastRun, problem, unchecked } = job
  const title = settings?.title || name
  const runs = useRunsOfJob(name)
  const playbook = usePlaybook(settings?.playbook ?? '', 0)
  const apps = useWorkloads().data?.apps ?? []
  const variables = playbook.data?.playbook?.variables ?? []
  const change = { to: '/automation/job/change', search: { name }, resetScroll: false } as const
  return (
    <Page
      title={title}
      path={path}
      about={{ kind: SubjectKind.JOB, name }}
      state={<State job={job} time={time} />}
      actions={
        <>
          <ChangeButton word="Run" subject={title} change={{ case: 'runJob', value: { name } }} />
          {lastRun?.canRetry && <RetryButton run={lastRun.id} subject={title} kind="filled" />}
          <Menu label={title}>
            <PowerOfJob job={job} />
            {!builtIn && <RemoveJob job={job} leave />}
          </Menu>
        </>
      }
    >
      {problem && (
        <Note mark="look" title="It does not start" action={unchecked && <ChangeButton word="Check" kind="filled" subject={title} change={{ case: 'checkPlaybook', value: { name: settings?.playbook ?? '', variables: settings?.variables } }} />}>
          {problem}
        </Note>
      )}
      <Halves
        kind="form"
        side={
          <>
            <Section title="When" actions={<ButtonLink word="Change" kind="link" label={`Change when ${title} starts`} {...change} search={{ name, part: 'when' }} />}>
              <div className="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-3">
                <When job={job} time={time} />
                {settings && !settings.on && <PowerOfJob job={job} />}
              </div>
            </Section>
            {!builtIn && playbook.data && (
              <Section title="With" actions={<ButtonLink word="Change" kind="link" label={`Change the values of ${title}`} {...change} search={{ name, part: 'with' }} />}>
                {variables.length > 0 ? <Values variables={variables} values={settings?.variables ?? {}} apps={apps} /> : <p className="text-bone-3">This playbook asks for nothing.</p>}
              </Section>
            )}
          </>
        }
      >
        <Section title="What" actions={playbook.data && <PlaybookLink name={settings?.playbook ?? ''}>Show playbook</PlaybookLink>}>
          {builtIn ? <p>{job.does}.</p> : <Load from={playbook}>{({ playbook, tasks }) => playbook && <div data-rows>{<TaskList tasks={tasks} />}<div className="pt-2"><Origin origin={originOf(playbook)} /></div></div>}</Load>}
        </Section>
      </Halves>
      <Section title="Results" note={`The last ${shownRuns} runs`}>
        <Load from={runs} waiting={<RunResults runs={undefined} time={time} />}>
          {({ entries }) => <RunResults runs={entries} time={time} retry={!unchecked} />}
        </Load>
      </Section>
    </Page>
  )
}

/** When a job starts, in a sentence or two. */
function When({ job: { settings, scheduleText, nextTime }, time }: { job: Job; time: NodeTime }) {
  if (!settings?.on) return <p>It is off. Otherwise it starts {scheduleText.replace(/^./, (letter) => letter.toLowerCase())}.</p>
  return (
    <p>
      {scheduleText}.{nextTime && ` Next ${time.next(nextTime)}.`}
    </p>
  )
}

/** Changes a job next to its page. part is what somebody wants to change, or everything. */
export function ChangeJob() {
  const { name = '', part } = useSearch({ from: '/automation/job/change' })
  const jobs = useJobs().data
  const job = jobs?.jobs.find((job) => job.name === name)
  return jobs && job && <JobForm key={JSON.stringify([name, job.settings])} job={job} part={part} timeZone={jobs.timeZone} />
}

function JobForm({ job: { name, settings, builtIn }, part, timeZone }: { job: Job; part?: 'when' | 'with'; timeZone: string }) {
  const { draft, change, savedBy, failed } = useDraft(`job ${name} ${part ?? ''}`, draftOf(settings))
  const form = useForm({ to: '/automation/job', search: { name } }, { savedBy, failed })
  const apps = useWorkloads().data?.apps ?? []
  const playbooks = usePlaybooks().data?.playbooks ?? []
  const { title, playbook, variables } = draft
  const isOther = playbook !== settings?.playbook
  const chosen = useChosenPlaybook({ what: 'playbook', playbook: isOther ? playbook : '', template: '', file: { repository: '', ref: '', path: '' }, content: '' })
  const known = playbooks.find(({ name }) => name === playbook)?.variables
  return (
    <PanelForm title={`Change ${settings?.title}`} form={form} disabled={isOther && !chosen} onSubmit={() => form.propose.mutate({ case: 'saveJob', value: { name, settings: { title, on: settings?.on ?? true, schedule: scheduleOf(draft), playbook, variables: known ? valuesFor(known, variables) : variables }, playbookVersion: chosen?.version } })}>
      {part !== 'with' && <WhenFields value={draft} onChange={change} apps={apps} timeZone={timeZone} builtIn={builtIn} />}
      {part !== 'when' && !builtIn && (
        <>
          <TextField title="Name of the job" required value={title} onChange={(title) => change({ title })} />
          <SelectField title="Playbook" value={playbook} onChange={(playbook) => change({ playbook, variables: {} })} options={playbooks.map((playbook) => [playbook.name, nameOfPlaybook(playbook)])} />
          <VariableFields variables={known ?? []} values={variables} onChange={(variables) => change({ variables })} apps={apps} />
          {chosen && <WhatItDoes reading={chosen.reading} />}
        </>
      )}
    </PanelForm>
  )
}
