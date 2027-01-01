import type { Playbook, PlaybookTemplate } from '../gen/nodekeep/v1/automation_pb'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { count, listOf } from '../ui/format'
import { nodeTime } from '../ui/node-time'
import { EntryPage, Line, Load } from '../ui/parts'
import { Table } from '../ui/table'
import { NameLink } from '../ui/table-parts'
import { nameOfPlaybook, originOf } from './automation-texts'
import { LastResult, Origin } from './last-result'
import { useAutomationCounts, useJobs, usePlaybooks, useTemplates } from './use-automation'

type Row = { template: PlaybookTemplate; own?: undefined } | { own: Playbook; template?: undefined }

const wordsOf = (playbook: Playbook) => {
  if (playbook.origin?.newerTime) return 'Newer in the repository'
  if (!playbook.check) return 'Not checked yet'
  return playbook.check.inPlace || playbook.check.changeCount === 0 ? '' : `${count(playbook.check.changeCount, 'change')} waiting`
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
          cell: ({ own }) => own && <LastResult about={{ kind: SubjectKind.PLAYBOOK, name: own.name }} run={own.lastRun} time={time} more={wordsOf(own) && <Line mark={own.origin?.newerTime ? 'better' : 'look'} className="type-small mt-1">{wordsOf(own)}</Line>} />,
        },
        {
          title: '',
          width: 160,
          cell: ({ template, own }) => {
            if (template) return <Actions><ButtonLink word="Add job" label={`Add job: ${template.title}`} to="/automation/add-job" search={{ template: template.name }} /></Actions>
            const { name, check } = own
            const title = nameOfPlaybook(own)
            const run = <ChangeButton word="Run" subject={title} change={{ case: 'runPlaybook', value: { name } }} />
            const look = <ChangeButton word="Check" subject={title} change={{ case: 'checkPlaybook', value: { name } }} />
            return (
              <Actions
                about={{ kind: SubjectKind.PLAYBOOK, name }}
                of={title}
                more={
                  <>
                    {check && look}
                    <ButtonLink word="Add job" label={`Add job: ${title}`} to="/automation/add-job" search={{ playbook: name }} />
                    <ChangeButton word="Remove" subject={title} change={{ case: 'removePlaybook', value: { name } }} />
                  </>
                }
              >
                {check ? run : look}
              </Actions>
            )
          },
        },
      ]}
    />
  )
}
