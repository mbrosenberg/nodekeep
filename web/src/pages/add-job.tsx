import { useSearch } from '@tanstack/react-router'
import { VariableKind } from '../gen/nodekeep/v1/automation_pb'
import { Choice, SaveOrCancel, SelectField, TextField } from '../ui/form'
import { Halves } from '../ui/halves'
import { LinkButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { listOf } from '../ui/format'
import { usePanel } from '../ui/panel-state'
import { Load, Note, Page, Section } from '../ui/parts'
import { useForm } from '../ui/propose'
import { nameForJob, nameOfPlaybook } from './automation-texts'
import { draftOf, scheduleOf } from './job-draft'
import { NextTimes } from './next-times'
import { PlaybookText, RepositoryFile } from './playbook-sources'
import { emptyPlaybook, type FileDraft } from './playbook-text'
import { useJobs, usePlaybooks, useTemplates } from './use-automation'
import { bringOf, useChosenPlaybook, type What } from './use-chosen-playbook'
import { useWorkloads } from './use-workloads'
import { VariableFields } from './variable-fields'
import { WhatItDoes } from './what-it-does'
import { WhenFields } from './when-fields'

const noFile: FileDraft = { repository: '', ref: '', path: '' }

/** One form for a job with its playbook and its time. */
export function AddJobPage() {
  const { template = '', playbook = '' } = useSearch({ from: '/automation/add-job' })
  const jobs = useJobs()
  const templates = useTemplates().data?.templates ?? []
  const playbooks = usePlaybooks().data?.playbooks ?? []
  const apps = useWorkloads().data?.apps ?? []
  const { draft, change, savedBy, failed } = useDraft('add job', {
    ...draftOf(undefined),
    title: undefined as string | undefined,
    what: (playbook ? 'playbook' : 'template') as What,
    template,
    playbook,
    file: noFile,
    content: emptyPlaybook,
  })
  const { propose, cancel } = useForm({ to: '/automation' }, { savedBy, failed })
  const { show } = usePanel()
  const chosen = useChosenPlaybook(draft)
  const variables = chosen?.reading.variables ?? []
  const title = draft.title ?? (chosen ? nameForJob(chosen.title, variables, draft.variables, apps) : '')
  // An app that somebody has chosen in one place is most likely the one for the other too.
  const meant = variables.find(({ kind }) => kind === VariableKind.APP)?.name
  const choose = (fields: Partial<typeof draft>) => change({ variables: {}, ...fields })
  const isUntouched = draft.what === 'here' && draft.content === emptyPlaybook
  const [first] = playbooks
  const save = () => {
    if (!chosen) return
    propose.mutate({
      case: 'saveJob',
      value: { settings: { title, on: true, schedule: scheduleOf(draft), playbook: draft.what === 'playbook' ? draft.playbook : '', variables: draft.variables }, brings: bringOf(draft, chosen) },
    })
  }
  return (
    <Page title="Add job" path={[{ title: 'Automation', link: { to: '/automation' } }]} text="A job is a playbook and the time at which it runs. It asks nobody then.">
      {failed && !propose.isPending && (
        <Note title="This did not work" action={<LinkButton onClick={() => show(failed.id)}>Show what happened</LinkButton>}>
          {failed.summary}
        </Note>
      )}
      <form
        aria-label="Add job"
        onSubmit={(event) => {
          event.preventDefault()
          save()
        }}
      >
        <Load from={jobs}>
          {({ timeZone }) => (
            <Halves
              kind="form"
              side={
                <>
                  {chosen && !isUntouched && <WhatItDoes reading={chosen.reading} limited={draft.what === 'github'} note="Its tasks, in their order" />}
                  <NextTimes value={draft} timeZone={timeZone} />
                </>
              }
              foot={
                <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
                  <SaveOrCancel cancel={cancel} pending={propose.isPending} disabled={!chosen || chosen.reading.problem !== ''} />
                  {draft.what !== 'playbook' && <span className="type-small text-bone-3">One Save makes playbook and job.</span>}
                </div>
              }
            >
              <Section title="What">
                <Choice<What>
                  label="What"
                  value={draft.what}
                  onChange={(what) => choose({ what })}
                  options={[
                    {
                      value: 'template',
                      title: 'A template',
                      text: templates.length > 0 ? `${listOf(templates.map(({ title }, index) => (index === 0 ? title : title.toLowerCase())))}.` : '',
                      more: <SelectField title="Template" required value={draft.template} onChange={(template) => choose({ template })} options={[['', 'Choose a template'], ...templates.map(({ name, title }): [string, string] => [name, title])]} hint={templates.find(({ name }) => name === draft.template)?.about} />,
                    },
                    {
                      value: 'playbook',
                      title: 'One of your playbooks',
                      text: first ? `One that is here already, ${nameOfPlaybook(first)} for example.` : 'There is none yet.',
                      disabled: !first,
                      more: <SelectField title="Playbook" required value={draft.playbook} onChange={(playbook) => choose({ playbook })} options={[['', 'Choose a playbook'], ...playbooks.map((playbook): [string, string] => [playbook.name, nameOfPlaybook(playbook)])]} />,
                    },
                    {
                      value: 'github',
                      title: 'A file from GitHub',
                      text: 'A playbook from one of your repositories.',
                      more: <RepositoryFile value={draft.file} onChange={(file) => choose({ file })} />,
                    },
                    {
                      value: 'here',
                      title: 'Write it here',
                      text: 'Start with an empty file, and insert tasks from a list.',
                      more: <PlaybookText content={draft.content} onChange={(content) => change({ content })} />,
                    },
                  ]}
                />
              </Section>
              <Section title="When">
                <WhenFields value={draft} timeZone={timeZone} apps={apps} onChange={(time) => change(time.app && meant && !draft.variables[meant] ? { ...time, variables: { ...draft.variables, [meant]: time.app } } : time)} />
              </Section>
              <Section title="With">
                <TextField title="Name of the job" required value={title} onChange={(title) => change({ title })} placeholder="Update Photos safely" />
                {chosen && !isUntouched && variables.length === 0 && <p className="type-small text-bone-3">This playbook asks for nothing else.</p>}
                <VariableFields variables={variables} values={draft.variables} apps={apps} onChange={(values) => change({ variables: values, ...(meant && values[meant] && !draft.app ? { app: values[meant] } : {}) })} />
              </Section>
            </Halves>
          )}
        </Load>
      </form>
    </Page>
  )
}
