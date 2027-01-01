import { useSearch } from '@tanstack/react-router'
import type { FormEvent } from 'react'
import { useDraft } from '../ui/draft'
import { CodeField, Fields, SaveOrCancel, TextField } from '../ui/form'
import { Load, Page } from '../ui/parts'
import { useForm } from '../ui/propose'
import { type At, parentOf, toPath } from './file-path'
import { stepsOf } from './file-places'
import { useFilePlaces } from './use-files'
import { useRunResult } from './use-run-result'

/** The text of a file, and which version of the file has it. */
interface Opened {
  text: string
  version: string
}

/** Changes a text file that a run has shown, or writes a new one. */
export function TextFilePage() {
  const { shown: run, volume, folder, path = '' } = useSearch({ from: '/storage/files/text' })
  const at = { volume, folder, path: path || undefined }
  const places = useFilePlaces()
  // The node forgets the text soon, so somebody who has changed it brings it back with the form.
  const { draft, change, savedBy } = useDraft('opened', { opened: undefined as Opened | undefined })
  const shown = useRunResult(draft.opened ? undefined : run, true)
  const opened = draft.opened ?? (shown.data && { text: shown.data.value, version: shown.data.version })
  const title = run ? (path.split('/').at(-1) ?? path) : 'Write text'
  return (
    <Page
      title={title}
      path={[{ title: 'Storage', link: { to: '/storage' } }, { title: 'Files', link: { to: '/storage/files' } }, ...stepsOf(places.data, { ...at, path: parentOf(path) || undefined })]}
      text={run ? 'Nodekeep keeps a copy of what was there for 30 days.' : 'A new file with a short text, such as the settings of an app.'}
    >
      {run && !opened ? <Load from={shown}>{() => null}</Load> : <TextEditor key={JSON.stringify([at, run])} at={at} opened={opened} onEdit={(changed) => change({ opened: changed ? opened : undefined })} savedBy={savedBy} />}
    </Page>
  )
}

interface TextEditorProps {
  at: At
  /** What is there. It is absent for a new file. */
  opened?: Opened
  onEdit: (changed: boolean) => void
  /** Says which run saves the file. */
  savedBy: (run: string) => void
}

function TextEditor({ at, opened, onEdit, savedBy: openedBy }: TextEditorProps) {
  const old = opened?.text
  const { draft, change, savedBy } = useDraft('file', { path: at.path ?? '', text: old ?? '' })
  const { path, text } = draft
  const { propose, cancel } = useForm({ to: '/storage/files', search: { ...at, path: parentOf(at.path ?? '') || undefined } }, { savedBy: (run) => {
    savedBy(run)
    openedBy(run)
  } })
  const save = (event: FormEvent) => {
    event.preventDefault()
    // A text field turns the line endings of Windows into others.
    const content = new TextEncoder().encode(old?.includes('\r\n') ? text.replace(/\r?\n/g, '\r\n') : text)
    propose.mutate({ case: 'changeFile', value: { ...toPath({ ...at, path }), version: opened?.version, to: { case: 'content', value: content } } })
  }
  const edit = (text: string) => {
    change({ text })
    onEdit(text !== old)
  }
  return (
    <form onSubmit={save} className="flex flex-col gap-10">
      {old === undefined && (
        <Fields>
          <TextField title="Name" value={path} onChange={(path) => change({ path })} placeholder="settings.json" hint="With the folders in front of it." required />
        </Fields>
      )}
      <CodeField label="Content" value={text} onChange={edit} />
      <SaveOrCancel cancel={cancel} disabled={path === '' || path.endsWith('/') || (old !== undefined && text === old)} pending={propose.isPending} />
    </form>
  )
}
