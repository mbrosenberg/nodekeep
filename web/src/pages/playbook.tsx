import { useMutation } from '@tanstack/react-query'
import { useSearch } from '@tanstack/react-router'
import { api, messageOf } from '../api'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { GetPlaybookResponse, ReadPlaybookResponse } from '../gen/nodekeep/v1/automation_pb'
import { Button, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, CodeField, Fields, SelectField, TextField } from '../ui/form'
import { count, nameOf, when } from '../ui/format'
import { Columns, Facts, Line, Load, Note, Page, Rows, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { useNotice } from '../ui/notice-context'
import { useSettled } from '../ui/use-settled'
import { useLeave } from '../ui/way-back'
import { LastRun, PlaybookState } from './automation'
import { GitHubAccess, Repositories } from './github'
import { isOfGitHub, savedText, textOf, type Text } from './playbook-text'
import { useReading } from './use-automation'
import { usePlaybook } from './use-playbook'
import { VariableFields } from './variable-fields'
import { Warnings } from './warnings'

const start = `- name: Say in a few words what this is for
  hosts: localhost
  gather_facts: false
  tasks:
`

/** Tasks to begin with. The first line of each has the indentation of a list of tasks. */
const snippets: [string, string][] = [
  ['', 'Choose one'],
  ['    - name: Back up the shop\n      nodekeep.core.backup:\n        app: shop\n', 'Back up an app'],
  ['    - name: Update the shop\n      nodekeep.core.app:\n        name: shop\n        version: newest\n', 'Update an app'],
  ['    - name: Restart the shop\n      nodekeep.core.app:\n        name: shop\n        state: restarted\n', 'Start, stop, or restart an app'],
  ['    - name: Wait until the shop answers\n      ansible.builtin.uri:\n        url: https://shop.home.example.dev/health\n      register: answer\n      until: answer.status == 200\n      retries: 20\n      delay: 3\n', 'Wait until an address answers'],
  ['    - name: Call the shop with a secret\n      ansible.builtin.uri:\n        url: https://shop.home.example.dev/release\n        headers:\n          Authorization: "Bearer {{ lookup(\'nodekeep.core.secret\', \'apps/shop/TOKEN\') }}"\n', 'Use a secret'],
  ['    - name: Say that it is done\n      nodekeep.core.message:\n        title: The shop is up to date\n', 'Send a message'],
  ['    - name: Write a file\n      ansible.builtin.copy:\n        dest: /etc/example.conf\n        content: |\n          key = value\n        mode: "0644"\n', 'Write a file on the node'],
]

const path = [{ title: 'Automation', link: { to: '/automation' } }, { title: 'Playbooks', link: { to: '/automation/playbooks' } }] as const

export function PlaybookPage() {
  const { name = '', version = 0 } = useSearch({ from: '/automation/playbook' })
  // A run of the playbook must not take the text away while someone edits it.
  const stored = usePlaybook(name, version)
  if (!name) return <NewPlaybook />
  return <Load from={stored}>{(data) => <Existing key={`${name} ${version || data.playbook?.version}`} data={data} />}</Load>
}

function NewPlaybook() {
  const { draft, change, savedBy } = useDraft('playbook', { name: '', from: 'here' as 'here' | 'github', text: { content: start, path: '' } as Text, repository: '', file: '' })
  const { name, from, text, repository, file } = draft
  const cancel = useLeave({ to: '/automation/playbooks' })
  const propose = usePropose({ to: { to: '/automation/playbook', search: { name } } }, savedBy)
  const ready = name !== '' && (from === 'here' || text.source !== undefined)
  return (
    <Page
      title="Add playbook"
      path={[...path]}
      actions={
        <>
          <Button word="Save" disabled={!ready || propose.isPending} onClick={() => propose.mutate({ case: 'savePlaybook', value: { name, new: true, ...savedText(text) } })} />
          <Button word="Cancel" onClick={cancel} />
        </>
      }
    >
      <Fields>
        <TextField title="Name" value={name} onChange={(name) => change({ name: name.toLowerCase().replace(/[^a-z0-9-]/g, '-') })} placeholder="update-shop" required />
      </Fields>
      <Choice
        label="Where the playbook is from"
        value={from}
        onChange={(from) => change({ from, text: { content: from === 'here' ? start : '', path: '' } })}
        options={[
          { value: 'here', title: 'Write it here' },
          { value: 'github', title: 'Take it from GitHub', text: 'Nodekeep keeps a copy, and gets a newer one when you say so.' },
        ]}
      />
      {from === 'github' && <Repository repository={repository} file={file} onChange={change} onOpen={(text) => change({ text })} />}
      {text.content !== '' && <Editor text={text} onChange={(content) => change({ text: { ...text, content } })} />}
    </Page>
  )
}

interface FileOnGitHub {
  repository: string
  /** Without one, it is the main branch. */
  ref?: string
  path: string
}

/** Gets a playbook from GitHub. */
function useFetch(onOpen: (text: Text) => void) {
  const { mutate, isPending, error } = useMutation({
    mutationFn: ({ repository, ref, path }: FileOnGitHub) => api.readPlaybook({ source: { repository, ref }, path }),
  })
  // Nobody waits for the answer any more after leaving the page.
  return {
    isPending,
    error,
    fetch: (file: FileOnGitHub, onError?: (error: unknown) => void) =>
      mutate(file, { onSuccess: ({ content, source, commit, secrets }) => onOpen({ content, source, path: file.path, file: { content, commit, secrets } }), onError }),
  }
}

interface RepositoryProps {
  repository: string
  /** The path of the playbook in the repository. */
  file: string
  onChange: (fields: { repository?: string; file?: string }) => void
  onOpen: (text: Text) => void
}

function Repository({ repository, file, onChange, onOpen }: RepositoryProps) {
  const { fetch, isPending, error } = useFetch(onOpen)
  return (
    <>
      <form
        className="flex flex-col gap-5"
        onSubmit={(event) => {
          event.preventDefault()
          fetch({ repository, path: file })
        }}
      >
        <Repositories value={repository} onChange={(repository) => onChange({ repository })} />
        <Fields>
          <TextField title="File" required value={file} onChange={(file) => onChange({ file })} placeholder="deploy/release.yml" />
          <Button word="Open" submit label="Open the playbook" className="self-end justify-self-start" disabled={!repository.trim() || isPending} />
        </Fields>
      </form>
      <GitHubAccess needs={['repositories']} error={error} />
    </>
  )
}

function Existing({ data: { playbook, content, versions } }: { data: GetPlaybookResponse }) {
  const { version: shown = 0 } = useSearch({ from: '/automation/playbook' })
  // A text belongs to the version that it was written for.
  const { draft, change, savedBy } = useDraft(`text of version ${playbook?.version}`, { text: textOf(playbook, content) })
  const { text } = draft
  // Whoever has checked a playbook with other values runs it with the same.
  const { draft: { values }, change: changeValues } = useDraft(`values of version ${playbook?.version}`, { values: {} as Record<string, string> })
  // Saving makes a new version, also of an older one. This address may stay with the one that it shows.
  const propose = usePropose({ to: { to: '/automation/playbook', search: { name: playbook?.name } } }, savedBy)
  const notice = useNotice()
  const { fetch, isPending } = useFetch((text) => change({ text }))
  if (!playbook) return null
  const { name, source } = playbook
  const newest = versions[0]?.number ?? 0
  const older = shown !== 0 && shown !== newest
  // Nodekeep does not know the commit of an old copy, so it can come again with the same text.
  const changed = text.content !== content || (text.file !== undefined && text.file.commit !== playbook.origin?.commit)
  return (
    <Page
      title={name}
      path={[...path]}
      text={playbook.description}
      about={{ kind: SubjectKind.PLAYBOOK, name: name }}
      status={!older && <PlaybookState playbook={playbook} />}
      actions={
        <>
          <ChangeButton word="Remove" subject={name} change={{ case: 'removePlaybook', value: { name } }} then={{ to: { to: '/automation/playbooks' } }} />
          {source && <Button word="Update" label={`Update ${name} from GitHub`} disabled={isPending} onClick={() => fetch({ ...source, path: playbook.path }, (error) => notice(messageOf(error)))} />}
          {!changed && !older && <Button word="Check" disabled={propose.isPending} onClick={() => propose.mutate({ case: 'checkPlaybook', value: { name, variables: values } })} />}
          {!changed && !older && playbook.check && <Button word="Run" disabled={propose.isPending} onClick={() => propose.mutate({ case: 'runPlaybook', value: { name, variables: values } })} />}
          <Button word="Save" disabled={(!changed && !older) || propose.isPending} onClick={() => propose.mutate({ case: 'savePlaybook', value: changed ? { name, ...savedText(text) } : { name, version: shown } })} />
        </>
      }
    >
      {older && <Note mark="look" title={`This is version ${shown}`} action={<ButtonLink word="Show" label="Show the newest version" to="/automation/playbook" search={{ name }} />}>Save it to use it again.</Note>}
      {!changed && !older && !playbook.check && <Note mark="none" title="See first what it would change">Press Check. Nodekeep runs a playbook only after a check of the same version.</Note>}
      <Editor text={text} onChange={(content) => change({ text: { ...text, content } })} values={values} onValues={(values) => changeValues({ values })}>
        <Section title="About">
          <Facts
            facts={[
              ['From', source ? `${source.repository}, ${playbook.path} in ${source.ref}` : 'Written here'],
              ['Checked', playbook.check?.time ? when(playbook.check.time) : 'Not this version'],
              ['Last run', <LastRun key="run" run={playbook.lastRun} />],
              ['Runs with', playbook.jobs.join(', ') || 'No job'],
            ]}
          />
        </Section>
        {versions.length > 1 && (
          <Section title="Versions">
            <Rows>
              {versions.map((version) => (
                <div key={version.number} className="flex items-center gap-4 py-2">
                  <span className="min-w-0 flex-1">
                    {version.number}
                    <span className="text-bone-3">{`, ${version.createTime ? when(version.createTime) : ''} by ${nameOf(version.actor)}`}</span>
                  </span>
                  {version.number !== (shown || newest) && <ButtonLink word="Show" label={`Show version ${version.number}`} to="/automation/playbook" search={{ name, version: version.number }} />}
                </div>
              ))}
            </Rows>
          </Section>
        )}
      </Editor>
    </Page>
  )
}

interface EditorProps {
  text: Text
  onChange: (content: string) => void
  values?: Record<string, string>
  onValues?: (values: Record<string, string>) => void
  children?: React.ReactNode
}

function Editor({ text, onChange, values, onValues, children }: EditorProps) {
  const { content } = text
  const reading = useReading(useSettled(content))
  return (
    <Columns
      side={
        <>
          <Load from={reading}>{(reading) => <Reading reading={reading} limited={isOfGitHub(text)} />}</Load>
          {values && onValues && reading.data && reading.data.variables.length > 0 && (
            <Section title="Other values" note="For one check or run">
              <VariableFields variables={reading.data.variables} values={values} onChange={onValues} />
            </Section>
          )}
          {children}
        </>
      }
    >
      <div className="max-w-80">
        <SelectField title="Insert a task" value="" options={snippets} onChange={(snippet) => onChange(`${content.replace(/\s*$/, '')}\n${snippet}`)} />
      </div>
      <CodeField label="Playbook" value={content} onChange={onChange} />
    </Columns>
  )
}

interface ReadingProps {
  reading: ReadPlaybookResponse
  /** Whether it gets only the secrets that it names. */
  limited: boolean
}

function Reading({ reading: { tasks, problem, warnings, secrets, computesSecrets }, limited }: ReadingProps) {
  return (
    <>
      {problem && <Note title="This cannot run">{problem}</Note>}
      {tasks.length > 0 && (
        <Section title="Order" note={count(tasks.length, 'task')}>
          <ol className="px-4 py-2">
            {tasks.map((task, index) => (
              <li key={index} className="flex items-baseline gap-2 py-2.5">
                <span className="type-mono text-bone-3 w-5">{index + 1}</span>
                <span className="min-w-0">
                  {task.title}
                  {task.title !== task.module && <span className="type-mono-small text-bone-3 block break-all">{task.module}</span>}
                </span>
              </li>
            ))}
          </ol>
        </Section>
      )}
      {(secrets.length > 0 || computesSecrets) && (
        <Section title="Secrets that it reads">
          <Rows>
            {secrets.map((secret) => (
              <p key={secret} className="type-mono-small py-2.5 break-all">
                {secret}
              </p>
            ))}
            {computesSecrets && (
              <Line mark="look" className="py-2.5">
                {limited ? 'It works out the name of another one while it runs, and does not get that one.' : 'It works out the name of another one while it runs.'}
              </Line>
            )}
          </Rows>
        </Section>
      )}
      {(!problem || warnings.length > 0) && (
        <Section title="What to know">
          <Rows>
            {!problem && (
              <Line mark="good" className="py-2.5">
                The playbook can run.
              </Line>
            )}
            <Warnings warnings={warnings} />
          </Rows>
        </Section>
      )}
    </>
  )
}
