import { useParams, useRouter } from '@tanstack/react-router'
import { useState } from 'react'
import { api, useCall } from '../api'
import type { App } from '../gen/nodekeep/v1/app_pb'
import { Button } from '../ui/action'
import { CodeField } from '../ui/form'
import { Columns, Load, Page } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { ComposeCheck } from './compose-check'

export function ComposePage() {
  const { name } = useParams({ from: '/apps/$name/compose' })
  // The text on the page must not change while someone edits it.
  const app = useCall(['compose', name], async (signal) => (await api.getApp({ name }, { signal })).app ?? null)
  return <Load from={app}>{(app) => app && <Editor app={app} />}</Load>
}

function Editor({ app }: { app: App }) {
  const [text, setText] = useState(app.compose)
  const router = useRouter()
  const propose = usePropose()
  const link = { to: '/apps/$name/configuration', params: { name: app.name } } as const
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
      <Columns side={<ComposeCheck name={app.name} compose={text} />}>
        <CodeField label="compose.yaml" value={text} onChange={setText} />
      </Columns>
    </Page>
  )
}
