import { useQuery } from '@tanstack/react-query'
import { useParams, useSearch } from '@tanstack/react-router'
import { useState } from 'react'
import { api } from '../api'
import type { App, SourceChange } from '../gen/nodekeep/v1/app_pb'
import { Button } from '../ui/action'
import { useDraft } from '../ui/draft'
import { CodeField } from '../ui/form'
import { count } from '../ui/format'
import { Columns, Difference, Load, Page, Section } from '../ui/parts'
import { useForm } from '../ui/propose'
import { ComposeCheck } from './compose-check'

export function ComposePage() {
  const { name } = useParams({ from: '/apps/$name/compose' })
  const { repository } = useSearch({ from: '/apps/$name/compose' })
  // The page always begins with the newest text, and it must not change while someone edits it.
  const app = useQuery({ queryKey: ['compose', name], queryFn: async ({ signal }) => (await api.getApp({ name }, { signal })).app ?? null, staleTime: Infinity, gcTime: 0 })
  return <Load from={app}>{(app) => app && <Editor key={`${name} ${repository}`} current={app} repository={repository} />}</Load>
}

interface EditorProps {
  current: App
  /** Whether to begin with what is new in the repository of the app. */
  repository?: boolean
}

function Editor({ current, repository }: EditorProps) {
  // The agent refuses to save the text if there is a newer version than the one that it comes
  // from, so both stay together, also if the app is loaded again.
  const [newest] = useState(current)
  const { draft, change: keepApp, savedBy: appSavedBy } = useDraft('app', { app: undefined as App | undefined })
  const app = draft.app ?? newest
  const news = repository ? app.sourceChange : undefined
  const start = news?.compose ?? app.compose
  const { draft: { text }, change, savedBy } = useDraft('compose', { text: start })
  const link = { to: '/apps/$name/settings', params: { name: app.name } } as const
  const { propose, cancel } = useForm(link, { savedBy: (run) => {
    savedBy(run)
    appSavedBy(run)
  } })
  const edit = (text: string) => {
    change({ text })
    keepApp({ app: text === start ? undefined : app })
  }
  return (
    <Page
      title="compose.yaml"
      path={[
        { title: 'Apps', link: { to: '/apps' } },
        { title: app.title, link },
      ]}
      text="Each version is kept. Values in braces, such as ${DB_PASSWORD}, come from Secrets."
      actions={
        <>
          <Button
            word="Save"
            disabled={text === app.compose && !news}
            busy={propose.isPending}
            onClick={() => propose.mutate({ case: 'editApp', value: { name: app.name, compose: text, version: app.version, sourceChange: news?.id } })}
          />
          <Button word="Cancel" onClick={cancel} />
        </>
      }
    >
      <Columns
        side={
          <>
            {news && <News change={news} repository={app.source?.repository ?? ''} />}
            <ComposeCheck app={app} compose={text} />
          </>
        }
      >
        <CodeField label="compose.yaml" value={text} onChange={edit} />
      </Columns>
    </Page>
  )
}

/** What is new in the repository, and what of it is not in the file yet. */
function News({ change, repository }: { change: SourceChange; repository: string }) {
  return (
    <>
      {change.conflicts.length > 0 && (
        <Section title="Not in this file yet">
          <p className="type-sentence text-bone-2">Your file has something else there. Take over what you need.</p>
          <Difference lines={change.conflicts} />
        </Section>
      )}
      <Section title={`New in ${repository}`} note={`${change.ref}, ${count(change.changes.length, 'line')}`}>
        <Difference lines={change.changes} />
      </Section>
    </>
  )
}
