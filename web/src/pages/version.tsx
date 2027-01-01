import { Code, ConnectError } from '@connectrpc/connect'
import { useParams } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import { api, Topic, useCall } from '../api'
import type { ListImageTagsResponse } from '../gen/nodekeep/v1/app_pb'
import type { GetContainerResponse } from '../gen/nodekeep/v1/container_pb'
import { Button } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, SearchField } from '../ui/form'
import { InPanel, PanelForm } from '../ui/panel-form'
import { Empty, Load, Waiting } from '../ui/parts'
import { useForm } from '../ui/propose'
import { useLeave } from '../ui/way-back'
import { GitHubAccess } from './github'
import { useContainer } from './use-container'

/** Chooses another version of the image of a container, among the tags of its registry. */
export function ChangeVersionOf() {
  const { name } = useParams({ from: '/containers/$name/version' })
  const details = useContainer(name).data
  return details && <Tags details={details} container={name} />
}

/** Whether the registry does not show an image, for which a token of GitHub can be missing. */
const isHidden = (error: unknown) => [Code.PermissionDenied, Code.NotFound].includes(ConnectError.from(error).code)

function Tags({ details: { workload: app, service, container }, container: name }: { details: GetContainerResponse; container: string }) {
  const tags = useCall(['image-tags', app, service], (signal) => api.listImageTags({ app, service }, { signal }), { topics: [Topic.SECRETS] })
  if (tags.error && !tags.data && container?.image.startsWith('ghcr.io/') && isHidden(tags.error)) return <NoTags container={name}><GitHubAccess needs={['images']} error={tags.error} /></NoTags>
  return <Load from={tags} waiting={<NoTags container={name}><Waiting /></NoTags>}>{(found) => <ChooseTag key={found.tag} app={app} service={service} container={name} found={found} />}</Load>
}

const parentOf = (container: string) => ({ to: '/containers/$name', params: { name: container } }) as const
const titleOf = (container: string) => `Version of ${container}`

/** The panel without a form, because there are no tags to choose from. */
function NoTags({ container, children }: { container: string; children: ReactNode }) {
  const leave = useLeave(parentOf(container))
  return (
    <InPanel title={titleOf(container)} leave={leave}>
      {children}
    </InPanel>
  )
}

const shownAtFirst = 20

function ChooseTag({ app, service, container, found }: { app: string; service: string; container: string; found: ListImageTagsResponse }) {
  const { draft, change, savedBy, failed } = useDraft(`version of ${found.image}`, { version: found.tag })
  const [text, setText] = useState('')
  const [length, setLength] = useState(shownAtFirst)
  const form = useForm(parentOf(container), { savedBy, failed })
  const { version } = draft
  const matching = found.tags.filter((tag) => tag.toLowerCase().includes(text.trim().toLowerCase()))
  return (
    <PanelForm title={titleOf(container)} form={form} disabled={!matching.includes(version) || version === found.tag} onSubmit={() => form.propose.mutate({ case: 'setAppVersion', value: { app, service, version } })}>
      <p className="type-sentence text-bone-2">
        The newest version comes first. Undo takes the change back.
        {found.database && ' The data of a database may not fit a version with another first number.'}
      </p>
      <SearchField title="Find a version" value={text} onChange={setText} />
      {matching.length > 0 ? (
        <Choice label="Version" options={matching.slice(0, length).map((tag) => ({ value: tag, title: tag, note: tag === found.tag && 'Runs now' }))} value={version} onChange={(version) => change({ version })} />
      ) : (
        <Empty>{text ? 'No version has this in its name.' : 'The registry has no version that fits this node.'}</Empty>
      )}
      {matching.length > length && <Button word="Show more" className="self-start" onClick={() => setLength(length + shownAtFirst)} />}
    </PanelForm>
  )
}
