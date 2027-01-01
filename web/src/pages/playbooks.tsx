import type { Playbook, PlaybookTemplate } from '../gen/nodekeep/v1/automation_pb'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { count, listOf } from '../ui/format'
import type { MarkKind } from '../ui/mark'
import { nodeTime } from '../ui/node-time'
import { EntryPage, Line, Load } from '../ui/parts'
import { Table } from '../ui/table'
import { NameLink } from '../ui/table-parts'
import { nameOfPlaybook, originOf } from './automation-texts'
import { LastResult, Origin } from './last-result'
import { useAutomationCounts, useJobs, usePlaybooks, useTemplates } from './use-automation'
import { missingIn } from './variable-values'

type Row = { template: PlaybookTemplate; own?: undefined } | { own: Playbook; template?: undefined }

/** What somebody should know about a playbook besides its last run. */
function newsOf({ origin, check, firstRunOf }: Playbook): { mark: MarkKind; text: string } | undefined {
  if (origin?.newerTime) return { mark: 'better', text: 'Newer in the repository' }
  if (!check) return firstRunOf ? { mark: 'none', text: `The first run of ${firstRunOf} checks it` } : { mark: 'look', text: 'Not checked yet' }
  return check.inPlace || check.changeCount === 0 ? undefined : { mark: 'look', text: `${count(check.changeCount, 'change')} waiting` }
}

function News({ playbook }: { playbook: Playbook }) {
  const news = newsOf(playbook)
  return news && <Line mark={news.mark} className="type-small mt-1">{news.text}</Line>
}

/** The playbooks that come with Nodekeep, and those of the user. */
export function PlaybooksPage() {
  const templates = useTemplates()
  const counts = useAutomationCounts()
  return (
    <EntryPage entry="automation" tab="Playbooks" counts={counts} actions={<ButtonLink word="Add playbook" to="/automation/add-playbook" />} text="A playbook is a list of tasks for the node. Ansible runs them, and a job runs them by itself.">
      <Load from={usePlaybooks()}>{({ playbooks }) => <Load from={templates}>{({ templates }) => <PlaybookTable playbooks={playbooks} templates={templates} />}</Load>}</Load>
    </EntryPage>
  )
}

function PlaybookTable({ playbooks, templates }: { playbooks: Playbook[]; templates: PlaybookTemplate[] }) {
  const time = nodeTime(useJobs().data?.timeZone ?? '')
  return (
    <Table<Row>
      label="Playbooks"
      groups={[
        { key: 'templates', title: 'Templates of Nodekeep', note: 'You only say for which app, and when.', rows: templates.map((template) => ({ template })) },
        { key: 'own', title: 'Yours', note: playbooks.length === 0 ? 'None yet. One can update several apps of a larger application in the right order, for example.' : undefined, rows: playbooks.map((own) => ({ own })) },
      ]}
      rowKey={({ template, own }) => (template ? `template ${template.name}` : own.name)}
      empty="There is no playbook."
      columns={[
        {
          title: 'Playbook',
          width: 440,
          cell: ({ template, own }) =>
            template ? (
              <>
                <span className="type-name">{template.title}</span>
                <span className="second-line">{template.about}</span>
              </>
            ) : (
              <>
                <NameLink to="/automation/playbook" search={{ name: own.name }}>
                  {nameOfPlaybook(own)}
                </NameLink>
                <Origin origin={originOf(own)} />
              </>
            ),
        },
        { title: 'Used by', rank: 2, width: 200, cell: ({ own }) => own && <span className="text-bone-2">{listOf(own.jobs) || <span className="text-bone-3">No job</span>}</span> },
        {
          title: 'Last run',
          stack: 'line',
          width: 320,
          cell: ({ own }) => own && <LastResult about={{ kind: SubjectKind.PLAYBOOK, name: own.name }} run={own.lastRun} time={time} more={<News playbook={own} />} />,
        },
        {
          title: '',
          width: 160,
          cell: ({ template, own }) => {
            if (template) return <Actions><ButtonLink word="Add job" label={`Add job: ${template.title}`} to="/automation/add-job" search={{ template: template.name }} /></Actions>
            const { name, check } = own
            const title = nameOfPlaybook(own)
            const run = <ChangeButton word="Run" subject={title} change={{ case: 'runPlaybook', value: { name } }} />
            const addJob = <ButtonLink word="Add job" label={`Add job: ${title}`} to="/automation/add-job" search={{ playbook: name }} />
            // Only a form asks for the values that it needs.
            const isReady = !missingIn(own.variables, {})
            const look = <ChangeButton word="Check" subject={title} change={{ case: 'checkPlaybook', value: { name } }} />
            return (
              <Actions
                about={{ kind: SubjectKind.PLAYBOOK, name }}
                of={title}
                more={
                  <>
                    {isReady && check && look}
                    {isReady && addJob}
                    <ChangeButton word="Remove" subject={title} change={{ case: 'removePlaybook', value: { name } }} />
                  </>
                }
              >
                {!isReady ? addJob : check ? run : look}
              </Actions>
            )
          },
        },
      ]}
    />
  )
}
