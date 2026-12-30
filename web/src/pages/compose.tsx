import { useQuery } from '@tanstack/react-query'
import { useParams, useRouter } from '@tanstack/react-router'
import { useState } from 'react'
import { api } from '../api'
import type { App } from '../gen/nodekeep/v1/app_pb'
import { Button } from '../ui/action'
import { CodeField } from '../ui/form'
import { Columns, Load, Page } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { ComposeCheck } from './compose-check'

export function ComposePage() {
  const { name } = useParams({ from: '/apps/$name/compose' })
  // The page always begins with the newest text, and it must not change while someone edits it.
  const app = useQuery({ queryKey: ['compose', name], queryFn: async ({ signal }) => (await api.getApp({ name }, { signal })).app ?? null, staleTime: Infinity, gcTime: 0 })
  return <Load from={app}>{(app) => app && <Editor key={name} current={app} />}</Load>
}

function Editor({ current }: { current: App }) {
  // The agent refuses to save the text if there is a newer version than the one that it comes
  // from, so both stay together, also if the app is loaded again.
  const [app] = useState(current)
  const [text, setText] = useState(app.compose)
  const router = useRouter()
  const link = { to: '/apps/$name/configuration', params: { name: app.name } } as const
  const propose = usePropose(link)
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
          <Button word="Cancel" onClick={() => void router.navigate(link)} />
          <Button
            word="Save"
            disabled={text === app.compose || propose.isPending}
            onClick={() => propose.mutate({ case: 'editApp', value: { name: app.name, compose: text, version: app.version } })}
          />
        </>
      }
    >
      <Columns side={<ComposeCheck app={app} compose={text} />}>
        <CodeField label="compose.yaml" value={text} onChange={setText} />
      </Columns>
    </Page>
  )
}
