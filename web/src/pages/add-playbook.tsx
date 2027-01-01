import { useSearch } from '@tanstack/react-router'
import { LinkButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, SaveOrCancel, TextField } from '../ui/form'
import { Halves } from '../ui/halves'
import { usePanel } from '../ui/panel-state'
import { Note, Page, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { useLeave } from '../ui/way-back'
import { PlaybookText, RepositoryFile } from './playbook-sources'
import { emptyPlaybook, type FileDraft } from './playbook-text'
import { useChosenPlaybook } from './use-chosen-playbook'
import { WhatItDoes } from './what-it-does'

/** Only these letters can be in the name of a playbook. */
const nameFrom = (title: string) => title.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(0, 40).replace(/-$/, '')

/** A new playbook, for whoever wants to check and run it before a job does. */
export function AddPlaybookPage() {
  const { from = 'github' } = useSearch({ from: '/automation/add-playbook' })
  const { draft, change, savedBy, failed } = useDraft('add playbook', { what: from, name: undefined as string | undefined, file: { repository: '', ref: '', path: '' } as FileDraft, content: emptyPlaybook })
  const { what, file, content } = draft
  const chosen = useChosenPlaybook({ what, file, content, template: '', playbook: '' })
  const isUntouched = what === 'here' && content === emptyPlaybook
  const name = draft.name ?? (isUntouched ? '' : nameFrom(chosen?.title ?? ''))
  const parent = { to: '/automation/playbooks' } as const
  const propose = usePropose({ to: { to: '/automation/playbook', search: { name } } }, savedBy)
  const cancel = useLeave(parent)
  const { show } = usePanel()
  return (
    <Page title="Add playbook" path={[{ title: 'Automation', link: { to: '/automation' } }, { title: 'Playbooks', link: parent }]} text="You can check what it would change before it runs. A job with a playbook of its own needs no more than Add job.">
      {failed && !propose.isPending && (
        <Note title="This did not work" action={<LinkButton onClick={() => show(failed.id)}>Show what happened</LinkButton>}>
          {failed.summary}
        </Note>
      )}
      <form
        aria-label="Add playbook"
        onSubmit={(event) => {
          event.preventDefault()
          propose.mutate({
            case: 'savePlaybook',
            value: { name, new: true, ...(what === 'github' ? { source: { repository: file.repository, ref: file.ref }, path: file.path, commit: chosen?.commit, secrets: chosen?.reading.secrets } : { content }) },
          })
        }}
      >
        <Halves
          kind="form"
          side={chosen && !isUntouched && <WhatItDoes reading={chosen.reading} limited={what === 'github'} note="Its tasks, in their order" />}
          foot={<SaveOrCancel cancel={cancel} pending={propose.isPending} disabled={!chosen || chosen.reading.problem !== ''} />}
        >
          <Section title="What">
            <Choice
              label="What"
              value={what}
              onChange={(what) => change({ what })}
              options={[
                { value: 'github', title: 'A file from GitHub', text: 'A playbook from one of your repositories.', more: <RepositoryFile value={file} onChange={(file) => change({ file })} /> },
                { value: 'here', title: 'Write it here', text: 'Start with an empty file, and insert tasks from a list.', more: <PlaybookText content={content} onChange={(content) => change({ content })} /> },
              ]}
            />
          </Section>
          <Section title="With">
            <TextField title="Name" required mono value={name} onChange={(name) => change({ name: name.toLowerCase().replace(/[^a-z0-9-]/g, '-') })} placeholder="release-photos" hint="Small letters, numbers, and hyphens. The list shows the name of its first play." />
          </Section>
        </Halves>
      </form>
    </Page>
  )
}
