import { Code, ConnectError } from '@connectrpc/connect'
import { useParams } from '@tanstack/react-router'
import { type FormEvent, useState } from 'react'
import { api, Topic, useCall } from '../api'
import type { ListImageTagsResponse } from '../gen/nodekeep/v1/app_pb'
import type { GetContainerResponse } from '../gen/nodekeep/v1/container_pb'
import { Button } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, SaveOrCancel, SearchField } from '../ui/form'
import { Empty, Load, Page } from '../ui/parts'
import { useForm } from '../ui/propose'
import { pathOf } from './container-path'
import { GitHubAccess } from './github'

/** Chooses another version of the image of a container, among the tags of its registry. */
export function VersionPage() {
  const { name } = useParams({ from: '/containers/$name/version' })
  const details = useCall(['container', name], (signal) => api.getContainer({ name }, { signal }), { topics: [Topic.WORKLOADS] })
  return (
    <Load from={details}>
      {(details) => (
        <Page
          title="Change the version"
          path={[...pathOf(details), { title: name, link: { to: '/containers/$name', params: { name } } }]}
          text={details.container?.image}
        >
          <Tags details={details} container={name} />
        </Page>
      )}
    </Load>
  )
}

/** Whether the registry does not show an image, for which a token of GitHub can be missing. */
const isHidden = (error: unknown) => [Code.PermissionDenied, Code.NotFound].includes(ConnectError.from(error).code)

function Tags({ details: { workload: app, service, container }, container: name }: { details: GetContainerResponse; container: string }) {
  const tags = useCall(['image-tags', app, service], (signal) => api.listImageTags({ app, service }, { signal }), { topics: [Topic.SECRETS] })
  if (tags.error && !tags.data && container?.image.startsWith('ghcr.io/') && isHidden(tags.error)) return <GitHubAccess needs={['images']} error={tags.error} />
  return <Load from={tags}>{(found) => <ChooseTag key={found.tag} app={app} service={service} container={name} found={found} />}</Load>
}

const shownAtFirst = 20

function ChooseTag({ app, service, container, found }: { app: string; service: string; container: string; found: ListImageTagsResponse }) {
  const { draft, change, savedBy } = useDraft(`version of ${found.image}`, { version: found.tag })
  const [text, setText] = useState('')
  const [length, setLength] = useState(shownAtFirst)
  const { propose, cancel } = useForm({ to: '/containers/$name', params: { name: container } }, { savedBy })
  const { version } = draft
  const matching = found.tags.filter((tag) => tag.toLowerCase().includes(text.trim().toLowerCase()))
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'setAppVersion', value: { app, service, version } })
  }
  return (
    <form onSubmit={save} className="flex max-w-3xl flex-col gap-4">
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
      {matching.length > length && <Button word="Show more" className="self-center" onClick={() => setLength(length + shownAtFirst)} />}
      <SaveOrCancel cancel={cancel} disabled={!matching.includes(version) || version === found.tag} pending={propose.isPending} />
    </form>
  )
}
