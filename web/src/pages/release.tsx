import { useMutation } from '@tanstack/react-query'
import { api, messageOf } from '../api'
import type { GetReleaseResponse } from '../gen/nodekeep/v1/release_pb'
import { Button, ChangeButton } from '../ui/action'
import { when } from '../ui/format'
import { useNotice } from '../ui/notice-context'
import { Item, Load, Note, Section } from '../ui/parts'
import { useRelease } from './use-session'

const Update = ({ version }: { version: string }) => <ChangeButton word="Update" subject="Nodekeep" change={{ case: 'updateNodekeep', value: { version } }} />

const WhatIsNew = ({ release }: { release: GetReleaseResponse }) => (
  <a href={release.notesUrl} target="_blank" rel="noreferrer" className="link">
    What is new
  </a>
)

/** Offers a newer version of Nodekeep, if there is one. */
export function NewerNote() {
  const { data } = useRelease()
  if (!data?.newer) return null
  return (
    <Note mark="better" title={`Nodekeep ${data.newer} is there`} action={<Update version={data.newer} />}>
      You have {data.version}. <WhatIsNew release={data} />
    </Note>
  )
}

/** The version of Nodekeep itself, with the newer one if there is any. */
export function NodekeepVersion() {
  return (
    <Section title="Nodekeep">
      <Load from={useRelease()}>{(release) => <Release release={release} />}</Load>
    </Section>
  )
}

function Release({ release }: { release: GetReleaseResponse }) {
  const { version, newer, checkTime } = release
  const notice = useNotice()
  const check = useMutation({ mutationFn: () => api.findRelease({}), onError: (error) => notice(messageOf(error)) })
  return (
    <Item
      title={`Version ${version}`}
      action={
        <span className="flex gap-1">
          <Button word="Check" label="Check for a new version" disabled={check.isPending} onClick={() => check.mutate()} />
          {newer && <Update version={newer} />}
        </span>
      }
    >
      {newer ? <>Version {newer} is there. <WhatIsNew release={release} />.</> : checkTime ? 'This is the newest version.' : 'Nodekeep has not found out yet whether there is a newer one.'} It looks for one every hour{checkTime && `, last ${when(checkTime)}`}.
    </Item>
  )
}
