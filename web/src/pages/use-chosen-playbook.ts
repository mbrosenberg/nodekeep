import type { MessageInitShape } from '@bufbuild/protobuf'
import { messageOf } from '../api'
import type { SaveJobSchema } from '../gen/nodekeep/v1/job_pb'
import { useSettled } from '../ui/use-settled'
import { nameOfPlaybook } from './automation-texts'
import type { FileDraft } from './playbook-text'
import { useReading, useTemplates } from './use-automation'
import { usePlaybookOnGitHub } from './use-github'
import { usePlaybook } from './use-playbook'
import type { Reading } from './what-it-does'

/** Where the playbook of a new job is from. */
export type What = 'template' | 'playbook' | 'github' | 'here'

interface Wanted {
  what: What
  template: string
  playbook: string
  file: FileDraft
  content: string
}

interface ChosenPlaybook {
  title: string
  reading: Reading
  /** The commit at which the user sees the file. */
  commit?: string
  /** The version that the user sees, of a playbook that is here already. */
  version?: number
}

const nothing: Reading = { tasks: [], variables: [], secrets: [], computesSecrets: false, problem: '', warnings: [] }

/** The title of the first play in the text of a playbook. */
const titleIn = (content: string) => /^-\s+name:\s*(.+)$/m.exec(content)?.[1]?.replace(/^(["'])(.*)\1$/, '$2') ?? ''

/** The playbook that somebody has chosen for a new job, with what it does. It is undefined until Nodekeep knows that. */
export function useChosenPlaybook({ what, template, playbook: name, file, content }: Wanted): ChosenPlaybook | undefined {
  const templates = useTemplates().data?.templates
  const stored = usePlaybook(what === 'playbook' ? name : '', 0)
  const settled = useSettled(JSON.stringify(what === 'github' ? file : { repository: '', ref: '', path: '' }))
  const onGitHub = usePlaybookOnGitHub(JSON.parse(settled) as FileDraft)
  const { playbook: known, tasks = [], content: text = '' } = (what === 'playbook' && name && stored.data) || {}
  const read = useSettled(what === 'here' ? content : text)
  const reading = useReading(read)
  if (what === 'template') {
    const found = templates?.find(({ name }) => name === template)
    return found && { title: found.title, reading: { ...nothing, tasks: found.tasks, variables: found.variables } }
  }
  if (what === 'playbook') {
    // What another playbook does must not stand next to the name of this one.
    if (known?.name !== name || !reading.data || reading.isPlaceholderData || read !== text) return undefined
    return { title: nameOfPlaybook(known), reading: { ...reading.data, tasks, variables: known.variables }, version: known.version }
  }
  if (what === 'here') return reading.data && { title: titleIn(content), reading: reading.data }
  if (!file.path) return undefined
  if (onGitHub.error) return { title: '', reading: { ...nothing, problem: messageOf(onGitHub.error) } }
  return onGitHub.data && { title: titleIn(onGitHub.data.content) || file.path, reading: onGitHub.data, commit: onGitHub.data.commit }
}

/** What a new job brings along, if its playbook is not here yet. */
export function bringOf({ what, template, file, content }: Wanted, { reading, commit }: ChosenPlaybook): NonNullable<MessageInitShape<typeof SaveJobSchema>['brings']> | undefined {
  if (what === 'template') return { case: 'template', value: template }
  if (what === 'github') return { case: 'playbook', value: { source: { repository: file.repository, ref: file.ref }, path: file.path, commit, secrets: reading.secrets } }
  return what === 'here' ? { case: 'playbook', value: { content } } : undefined
}
