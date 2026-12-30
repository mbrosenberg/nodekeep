import { useMutation } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { api, messageOf, Topic, useCall } from '../api'
import type { GetMessagesResponse } from '../gen/nodekeep/v1/message_pb'
import type { GetReleaseResponse } from '../gen/nodekeep/v1/release_pb'
import { Button, ButtonLink, ChangeButton } from '../ui/action'
import { when } from '../ui/format'
import { useNotice } from '../ui/notice-context'
import { Facts, Load, Note, Page, Section } from '../ui/parts'
import { saveFile } from '../ui/save-file'
import { GitHubSettings } from './github'
import { useMessages } from './use-messages'

export function SettingsPage() {
  return (
    <Page title="Settings">
      <Section title="Nodekeep">
        <Load from={useCall(['release'], (signal) => api.getRelease({}, { signal }), { topics: [Topic.SETTINGS] })}>{(release) => <Release release={release} />}</Load>
      </Section>
      <Load from={useMessages()}>{(messages) => <Messages messages={messages} />}</Load>
      <Section title="GitHub">
        <GitHubSettings />
      </Section>
      <Section title="Configuration">
        <Export />
      </Section>
    </Page>
  )
}

/** What something is, and the button for it. */
function Item({ title, action, children }: { title: ReactNode; action?: ReactNode; children?: ReactNode }) {
  return (
    <div className="card flex flex-wrap items-center gap-x-5 gap-y-3 px-4 py-3">
      <div className="min-w-0 flex-1 basis-60">
        <p>{title}</p>
        {children && <p className="text-muted font-sans">{children}</p>}
      </div>
      {action}
    </div>
  )
}

function Release({ release: { version, newer, notesUrl, checkTime } }: { release: GetReleaseResponse }) {
  if (newer) {
    return (
      <Item title={`Version ${version}`} action={<ChangeButton word="Update" subject="Nodekeep" change={{ case: 'updateNodekeep', value: { version: newer } }} />}>
        Version {newer} is there.{' '}
        <a href={notesUrl} target="_blank" rel="noreferrer" className="link">
          What is new
        </a>
      </Item>
    )
  }
  return <Item title={`Version ${version}`}>{checkTime ? `There was no newer version ${when(checkTime)}.` : 'The daily scan also looks for a new version.'}</Item>
}

function Messages({ messages: { settings, kinds, problem, problemTime } }: { messages: GetMessagesResponse }) {
  if (!settings?.pushAddress && !settings?.email) {
    return (
      <Section title="Messages">
        <Item title="Off" action={<ButtonLink word="Turn on" label="Turn on messages" to="/settings/messages" />}>
          Nodekeep can tell you on your phone or by email when something does not work, or when there is a patch for a vulnerability.
        </Item>
      </Section>
    )
  }
  const wanted = kinds.filter(({ name }) => !settings.muted.includes(name))
  return (
    <Section
      title="Messages"
      actions={
        <>
          <ChangeButton word="Test" subject="messages" change={{ case: 'sendMessage', value: { title: 'A test', text: 'Messages from Nodekeep arrive here.' } }} />
          <ButtonLink word="Change" label="Change messages" to="/settings/messages" />
        </>
      }
    >
      {problem && (
        <Note tone="high" title={`A message has not arrived${problemTime ? ` ${when(problemTime)}` : ''}`}>
          {problem}
        </Note>
      )}
      <Facts
        facts={[
          ...(settings.pushAddress ? [['Phone', settings.pushAddress] as [string, ReactNode]] : []),
          ...(settings.email ? [['Email', settings.email.to] as [string, ReactNode]] : []),
          ['About', wanted.length > 0 ? wanted.map(({ title }) => title).join(', ') : 'Only what your playbooks send'],
        ]}
      />
    </Section>
  )
}

function Export() {
  const notice = useNotice()
  const download = useMutation({
    mutationFn: () => api.exportSettings({}),
    onSuccess: ({ content }) => saveFile('nodekeep.yaml', content),
    onError: (error) => notice(messageOf(error)),
  })
  return (
    <Item title="All settings in one file" action={<Button word="Download" label="Download all settings" disabled={download.isPending} onClick={() => download.mutate()} />}>
      Apps, addresses, rules, jobs, and people, without secrets. It is there to read and to compare. To move to another node, restore a backup.
    </Item>
  )
}
