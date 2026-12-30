import { useRouter, useSearch } from '@tanstack/react-router'
import { useState } from 'react'
import type { Job, Playbook } from '../gen/nodekeep/v1/automation_pb'
import type { Workload } from '../gen/nodekeep/v1/workload_pb'
import { Button, ChangeButton } from '../ui/action'
import { DaysField, Fields, SelectField, TextField, TimeField, Toggle } from '../ui/form'
import { when } from '../ui/format'
import { Columns, Empty, Facts, Load, Note, Page, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { LastRun } from './automation'
import { VariableFields } from './variable-fields'
import { draftOf, type JobDraft, scheduleOf, useJobs, usePlaybooks, useReading } from './use-automation'
import { usePlaybook } from './use-playbook'
import { useWorkloads } from './use-workloads'

export function JobPage() {
  const { name } = useSearch({ from: '/automation/job' })
  const jobs = useJobs()
  const playbooks = usePlaybooks()
  const workloads = useWorkloads()
  return (
    <Load from={jobs}>
      {({ jobs, timeZone }) => (
        <Load from={playbooks}>
          {({ playbooks }) => (
            <Load from={workloads}>
              {({ apps }) => {
                const job = jobs.find((job) => job.name === name)
                if (name && !job) return <Page title="Job"><Empty>There is no such job.</Empty></Page>
                return <Editor key={name} job={job} playbooks={playbooks} apps={apps} timeZone={timeZone} />
              }}
            </Load>
          )}
        </Load>
      )}
    </Load>
  )
}

function Editor({ job, playbooks, apps, timeZone }: { job: Job | undefined; playbooks: Playbook[]; apps: Workload[]; timeZone: string }) {
  const [draft, setDraft] = useState<JobDraft>(() => {
    const draft = draftOf(job?.settings)
    return { ...draft, playbook: draft.playbook || (playbooks[0]?.name ?? ''), app: draft.app || (apps[0]?.name ?? '') }
  })
  const change = (part: Partial<JobDraft>) => setDraft({ ...draft, ...part })
  const router = useRouter()
  const propose = usePropose()
  const own = !job?.builtIn
  const title = job?.settings?.title ?? 'New job'
  const kinds: [JobDraft['kind'], string][] = [
    ['daily', 'At a time'],
    ['hours', 'Every few hours'],
  ]
  if (own && apps.length > 0) kinds.push(['version', 'After a new version'])
  return (
    <form
      className="contents"
      onSubmit={(event) => {
        event.preventDefault()
        const { title, on, playbook, variables } = draft
        propose.mutate({ case: 'saveJob', value: { name: job?.name ?? '', settings: { title, on, schedule: scheduleOf(draft), playbook, variables } } })
      }}
    >
      <Page
        title={title}
        path={[{ title: 'Automation', link: { to: '/automation' } }]}
        text={job?.does ?? 'Runs one of your playbooks by itself.'}
        actions={
          <>
            {job && own && <ChangeButton word="Remove" subject={title} change={{ case: 'removeJob', value: { name: job.name } }} />}
            {job && <ChangeButton word="Run" subject={title} change={{ case: 'runJob', value: { name: job.name } }} />}
            <Button word="Cancel" onClick={() => void router.navigate({ to: '/automation' })} />
            <Button word="Save" submit disabled={propose.isPending || (own && playbooks.length === 0)} />
          </>
        }
      >
        {own && playbooks.length === 0 && <Note tone="high" title="Add a playbook first">A job runs one of your playbooks.</Note>}
        {job?.problem && <Note tone="high" title="The last start did not work">{job.problem}</Note>}
        <Columns
          side={
            job && (
              <Facts
                facts={[
                  ['Next start', job.nextTime ? when(job.nextTime) : draft.on ? 'When there is a new version' : 'It is off'],
                  ['Last run', <LastRun key="run" run={job.lastRun} />],
                ]}
              />
            )
          }
        >
          <div className="card">
            <Toggle title="On" text="Otherwise it only starts when you press Run." checked={draft.on} onChange={(on) => change({ on })} />
          </div>
          <Section title="When it starts" note={`Times of ${timeZone}`}>
            <Fields>
              <SelectField title="Starts" value={draft.kind} onChange={(kind) => change({ kind: kind as JobDraft['kind'] })} options={kinds} />
              {draft.kind === 'daily' && <TimeField title="Time" value={draft.time} onChange={(time) => change({ time })} />}
              {draft.kind === 'hours' && <TextField title="Hours in between" numeric required value={draft.hours} onChange={(hours) => change({ hours: hours.replace(/\D/g, '') })} hint="Counted from midnight" />}
              {draft.kind === 'version' && <SelectField title="App" value={draft.app} onChange={(app) => change({ app })} options={apps.map((app) => [app.name, app.title])} />}
            </Fields>
            {draft.kind === 'daily' && <DaysField title="Days" value={draft.days} onChange={(days) => change({ days })} />}
          </Section>
          {own && (
            <Section title="What it does">
              <Fields>
                <TextField title="Name" required value={draft.title} onChange={(title) => change({ title })} placeholder="Update the shop" />
                <SelectField title="Playbook" value={draft.playbook} onChange={(playbook) => change({ playbook, variables: {} })} options={playbooks.map((playbook) => [playbook.name, playbook.name])} />
              </Fields>
              {draft.playbook && <Variables playbook={draft.playbook} values={draft.variables} onChange={(variables) => change({ variables })} />}
            </Section>
          )}
        </Columns>
      </Page>
    </form>
  )
}

function Variables({ playbook, values, onChange }: { playbook: string; values: Record<string, string>; onChange: (values: Record<string, string>) => void }) {
  const content = usePlaybook(playbook, 0).data?.content ?? ''
  const variables = useReading(content).data?.variables ?? []
  return <VariableFields variables={variables} values={values} onChange={onChange} />
}
