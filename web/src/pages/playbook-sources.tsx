import { useState } from 'react'
import type { Repository } from '../gen/nodekeep/v1/app_pb'
import { CodeField, PickField, SelectField, TextField } from '../ui/form'
import { count } from '../ui/format'
import { Load, Note } from '../ui/parts'
import { useSettled } from '../ui/use-settled'
import { GitHubAccess } from './github'
import { type FileDraft, snippets } from './playbook-text'
import { useBranches, useRepositories, useRepositoryPlaybooks } from './use-github'

interface RepositoryFileProps {
  value: FileDraft
  onChange: (value: FileDraft) => void
}

const another = ' '

/** Asks for a playbook in a repository on GitHub, and lists those that are there. */
export function RepositoryFile({ value, onChange }: RepositoryFileProps) {
  const repositories = useRepositories()
  const known = repositories.data?.repositories ?? []
  const [chosen, setOther] = useState<boolean>()
  // Whoever comes back to the form may have entered one that is not in the list.
  const isOther = chosen ?? (value.repository !== '' && !known.some(({ name }) => name === value.repository))
  const typed = !repositories.isPending && (known.length === 0 || isOther)
  const choose = (repository: string) => onChange({ repository, ref: '', path: '' })
  const titleFor = ({ name, description }: Repository) => (description ? `${name}, ${description}` : name)
  const settled = useSettled(value.repository.trim())
  const repository = typed ? settled : value.repository
  const files = useRepositoryPlaybooks(repository, value.ref)
  const branches = useBranches(files.data ? repository : '')
  return (
    <>
      {known.length > 0 && (
        <SelectField
          title="Repository"
          required
          value={isOther ? another : value.repository}
          onChange={(name) => {
            setOther(name === another)
            choose(name.trim())
          }}
          options={[['', 'Choose a repository'], ...known.map((repository): [string, string] => [repository.name, titleFor(repository)]), [another, 'Another one']]}
          hint={isOther ? undefined : `One of the ${count(known.length, 'repository', 'repositories')} that Nodekeep may read.`}
        />
      )}
      {typed && <TextField title={known.length > 0 ? 'Name or address' : 'Repository'} required mono value={value.repository} onChange={choose} placeholder="example/ops" hint="Name or address. A public one needs no token." />}
      <GitHubAccess needs={['repositories']} error={files.error} />
      {files.data && branches.data && branches.data.branches.length > 1 && (
        <SelectField title="Branch" value={files.data.source?.ref ?? ''} onChange={(ref) => onChange({ ...value, ref, path: '' })} options={branches.data.branches.map((branch) => [branch, branch])} />
      )}
      {repository && !files.error && (
        <Load from={files}>
          {({ playbooks, source, incomplete }) => (
            <>
              {playbooks.length > 0 ? (
                <PickField
                  title="File"
                  value={value.path}
                  onChange={(path) => onChange({ ...value, ref: source?.ref ?? '', path })}
                  options={playbooks.map(({ path, title, taskCount, problem }) => ({ value: path, note: problem || [title, count(taskCount, 'task')].filter(Boolean).join(', '), disabled: problem !== '' }))}
                  hint={
                    <>
                      {count(playbooks.length, 'playbook')} on <span className="type-mono-small">{source?.ref}</span>. Nodekeep keeps a copy, and gets a newer one when you say so.
                    </>
                  }
                />
              ) : (
                <Note mark="none" title="There is no playbook in this repository">{incomplete ? '' : 'A playbook is a file with the ending yml or yaml that is a list of plays.'}</Note>
              )}
              {incomplete && <TextField title="Another file" mono value={playbooks.some(({ path }) => path === value.path) ? '' : value.path} onChange={(path) => onChange({ ...value, ref: source?.ref ?? '', path })} placeholder="deploy/release.yml" hint={incomplete} />}
            </>
          )}
        </Load>
      )}
    </>
  )
}

/** The text of a playbook, with tasks to begin with. */
export function PlaybookText({ content, onChange }: { content: string; onChange: (content: string) => void }) {
  return (
    <>
      <div className="max-w-80">
        <SelectField title="Insert a task" value="" options={snippets} onChange={(snippet) => onChange(`${content.replace(/\s*$/, '')}\n${snippet}`)} />
      </div>
      <CodeField label="Playbook" value={content} onChange={onChange} />
    </>
  )
}
