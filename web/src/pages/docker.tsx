import { Link, useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { type FormEvent, type ReactNode, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api, Topic, useCall } from '../api'
import type { Image, VolumeFile } from '../gen/nodekeep/v1/docker_pb'
import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { Actions, Button, ButtonLink, ChangeButton } from '../ui/action'
import { CodeField, Fields, FileField, TextField } from '../ui/form'
import { bytes, count, sum, when } from '../ui/format'
import { Icon } from '../ui/icons'
import { Load, Page, Section, Status, Table, Tabs } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { stateOf } from './container-state'
import { Power } from './power'
import { useWorkloads } from './use-workloads'

const topics = [Topic.DOCKER, Topic.WORKLOADS]

function DockerPage({ actions, children }: { actions?: ReactNode; children: ReactNode }) {
  const { data } = useWorkloads()
  const strangers = data?.unmanaged.length ?? 0
  return (
    <Page title="Docker" text="What lies below your apps and the platform." actions={actions}>
      <Tabs
        label="Docker"
        tabs={[
          { title: 'Images', link: { to: '/docker' } },
          { title: 'Volumes', link: { to: '/docker/volumes' } },
          { title: strangers ? `Not managed (${strangers})` : 'Not managed', link: { to: '/docker/unmanaged' } },
        ]}
      />
      {children}
    </Page>
  )
}

const needed = (image: Image) => image.containers.length > 0 || image.keptFor.length > 0
const nameOfImage = (image: Image) => image.names[0] ?? image.id.replace('sha256:', '').slice(0, 12)

export function ImagesPage() {
  const images = useCall(['images'], (signal) => api.listImages({}, { signal }), { topics })
  const unused = images.data?.images.filter((image) => !needed(image)) ?? []
  return (
    <DockerPage actions={unused.length > 0 && <ChangeButton word="Clean up" subject="images" change={{ case: 'removeImages', value: {} }} />}>
      <Load from={images}>
        {({ images }) => (
          <Section title={count(images.length, 'image')} note={unused.length > 0 && `Nobody needs ${unused.length}, which frees ${bytes(sum(unused.map((image) => Number(image.ownBytes))))}`}>
            <Table
              label="Images"
              rows={images}
              rowKey={(image) => image.id}
              empty="There is no image on this node."
              columns={[
                {
                  title: 'Image',
                  cell: (image) => (
                    <>
                      <span className="break-all">{nameOfImage(image)}</span>
                      {image.names.length === 0 && <span className="text-muted block font-sans">A newer one has its name now</span>}
                    </>
                  ),
                },
                {
                  title: 'Used by',
                  cell: (image) =>
                    image.containers.length > 0 ? (
                      image.containers.join(', ')
                    ) : (
                      <span className="text-muted">{image.keptFor.length > 0 ? `kept for ${image.keptFor.join(', ')} to go back` : 'nobody'}</span>
                    ),
                },
                { title: 'Size', cell: (image) => <span className="whitespace-nowrap">{bytes(image.sizeBytes)}</span> },
                { title: 'Created', wide: true, cell: (image) => image.createTime && <span className="whitespace-nowrap">{when(image.createTime)}</span> },
                {
                  title: '',
                  cell: (image) =>
                    image.containers.length === 0 && (
                      <Actions>
                        <ChangeButton compact word="Remove" subject={nameOfImage(image)} change={{ case: 'removeImages', value: { ids: [image.id] } }} />
                      </Actions>
                    ),
                },
              ]}
            />
          </Section>
        )}
      </Load>
    </DockerPage>
  )
}

/** Docker makes up a long name if nobody gives one. */
const shortName = (name: string) => (/^[0-9a-f]{64}$/.test(name) ? name.slice(0, 12) : name)

export function VolumesPage() {
  // Docker counts all files each time.
  const volumes = useCall(['volumes'], (signal) => api.listVolumes({}, { signal }), { topics })
  return (
    <DockerPage>
      <Load from={volumes}>
        {({ volumes }) => (
          <Table
            label="Volumes"
            rows={volumes}
            rowKey={(volume) => volume.name}
            empty="There is no volume on this node."
            columns={[
              {
                title: 'Volume',
                cell: (volume) =>
                  volume.hasFiles ? (
                    <Link to="/docker/volumes/$name" params={{ name: volume.name }} className="link break-all">
                      {shortName(volume.name)}
                    </Link>
                  ) : (
                    shortName(volume.name)
                  ),
              },
              { title: 'App', cell: (volume) => volume.app },
              { title: 'Used by', wide: true, cell: (volume) => volume.containers.join(', ') || <span className="text-muted">nobody</span> },
              { title: 'Size', cell: (volume) => <span className="whitespace-nowrap">{bytes(volume.sizeBytes)}</span> },
              {
                title: '',
                cell: (volume) =>
                  volume.containers.length === 0 && (
                    <Actions>
                      <ChangeButton compact word="Remove" subject={shortName(volume.name)} change={{ case: 'removeVolume', value: { name: volume.name } }} />
                    </Actions>
                  ),
              },
            ]}
          />
        )}
      </Load>
    </DockerPage>
  )
}

export function UnmanagedPage() {
  const workloads = useWorkloads()
  return (
    <DockerPage>
      <p className="text-muted max-w-[70ch] font-sans">Somebody has started these without Nodekeep, so nobody updates them or backs them up. Take a container over to make it an app, or remove it.</p>
      <Load from={workloads}>
        {({ unmanaged }) => (
          <Table
            label="Containers that nobody manages"
            rows={unmanaged}
            rowKey={(container: Container) => container.id}
            empty="Nodekeep manages all containers."
            columns={[
              {
                title: 'Container',
                cell: (container) => (
                  <>
                    <Link to="/containers/$name" params={{ name: container.name }} className="link">
                      {container.name}
                    </Link>
                    <span className="text-muted block break-all">{container.image}</span>
                  </>
                ),
              },
              { title: 'State', cell: (container) => <Status tone={stateOf(container).tone}>{stateOf(container).text}</Status> },
              {
                title: '',
                cell: (container) => (
                  <Actions>
                    <ButtonLink word="Take over" to="/add-app" search={{ container: container.name }} />
                    <Power compact single canStop subject={container.name} workload="" containers={[container]} />
                    <ChangeButton compact word="Remove" subject={container.name} change={{ case: 'removeContainer', value: { name: container.name } }} />
                  </Actions>
                ),
              },
            ]}
          />
        )}
      </Load>
    </DockerPage>
  )
}

const volumePath = (name: string, folders: string[]) => [
  { title: 'Docker', link: { to: '/docker' } as const },
  { title: 'Volumes', link: { to: '/docker/volumes' } as const },
  ...[name, ...folders].map((title, index) => ({ title: shortName(title), link: { to: '/docker/volumes/$name', params: { name }, search: { path: folders.slice(0, index).join('/') || undefined } } as const })),
]

const parent = (path: string) => path.split('/').slice(0, -1).join('/')
const join = (folder: string, name: string) => (folder ? `${folder}/${name}` : name)

export function VolumeFilesPage() {
  const { name } = useParams({ from: '/docker/volumes/$name' })
  const { path: folder = '' } = useSearch({ from: '/docker/volumes/$name' })
  const files = useCall(['volume-files', name, folder], (signal) => api.listVolumeFiles({ volume: name, path: folder }, { signal }), { topics })
  const folders = folder.split('/').filter(Boolean)
  const link = (path: string) => ({ to: '/docker/volumes/$name', params: { name }, search: { path: path || undefined } }) as const
  const rows: ({ up: true; name: string } | (VolumeFile & { up?: undefined }))[] = [...(folder ? [{ up: true as const, name: '..' }] : []), ...(files.data?.files ?? [])]
  return (
    <Page
      title={shortName(folders.at(-1) ?? name)}
      path={volumePath(name, folders).slice(0, -1)}
      text={files.data && (files.data.containers.length > 0 ? `Used by ${files.data.containers.join(', ')}` : 'Nobody uses it')}
      actions={<ButtonLink word="Add file" to="/docker/volumes/$name/file" params={{ name }} search={{ path: folder ? `${folder}/` : undefined }} />}
    >
      <Load from={files}>
        {({ more }) => (
          <>
            <Table
              label="Files"
              rows={rows}
              rowKey={(file) => file.name}
              empty="It is empty."
              columns={[
                {
                  title: 'Name',
                  cell: (file) =>
                    file.up || file.folder ? (
                      <Link {...link(file.up ? parent(folder) : join(folder, file.name))} className="link flex items-center gap-2 break-all">
                        <Icon name="folder" />
                        {file.name}
                      </Link>
                    ) : (
                      <span className="break-all">{file.name}</span>
                    ),
                },
                { title: 'Size', cell: (file) => !file.up && !file.folder && <span className="whitespace-nowrap">{bytes(file.sizeBytes)}</span> },
                { title: 'Changed', wide: true, cell: (file) => !file.up && file.changeTime && <span className="whitespace-nowrap">{when(file.changeTime)}</span> },
                {
                  title: '',
                  cell: (file) =>
                    !file.up &&
                    !file.folder && (
                      <Actions>
                        <ChangeButton word="Show" subject={file.name} change={{ case: 'showFile', value: { volume: name, path: join(folder, file.name) } }} />
                        <ChangeButton
                          compact
                          word="Remove"
                          subject={file.name}
                          change={{ case: 'changeFile', value: { volume: name, path: join(folder, file.name), to: { case: 'remove', value: true } } }}
                        />
                      </Actions>
                    ),
                },
              ]}
            />
            {more && <p className="text-muted font-sans">There are more files. Only 1000 are shown.</p>}
          </>
        )}
      </Load>
    </Page>
  )
}

/** Changes a text file that a run has shown, or adds a new file. */
export function VolumeFilePage() {
  const { name } = useParams({ from: '/docker/volumes/$name/file' })
  const { path = '', run } = useSearch({ from: '/docker/volumes/$name/file' })
  const shown = useQuery({
    queryKey: ['run-result', run],
    queryFn: ({ signal }) => api.getRunResult({ runId: run ?? '' }, { signal }),
    enabled: run !== undefined,
    gcTime: 0,
  })
  const folders = parent(path).split('/').filter(Boolean)
  const title = run ? (path.split('/').at(-1) ?? path) : 'Add file'
  return (
    <Page title={title} path={volumePath(name, folders)} text="Nodekeep keeps a copy of what was there for 30 days.">
      {run ? <Load from={shown}>{({ value }) => <FileEditor volume={name} path={path} text={value} />}</Load> : <FileEditor volume={name} path={path} />}
    </Page>
  )
}

function FileEditor({ volume, path: before, text: old }: { volume: string; path: string; text?: string }) {
  const [path, setPath] = useState(before)
  const [text, setText] = useState(old ?? '')
  const [file, setFile] = useState<File>()
  const propose = usePropose()
  const navigate = useNavigate()
  const save = async (event: FormEvent) => {
    event.preventDefault()
    const content = file ? new Uint8Array(await file.arrayBuffer()) : new TextEncoder().encode(text)
    propose.mutate({ case: 'changeFile', value: { volume, path, to: { case: 'content', value: content } } })
  }
  const choose = (file: File | undefined) => {
    setFile(file)
    if (file && (path === '' || path.endsWith('/'))) setPath(path + file.name)
  }
  return (
    <form onSubmit={(event) => void save(event)} className="flex flex-col gap-6">
      {old === undefined && (
        <Fields>
          <TextField title="Path in the volume" value={path} onChange={setPath} placeholder="folder/settings.json" required />
          <FileField title="File from this computer" onChoose={choose} hint="At most 3 MB. Leave it empty to write a text below." />
        </Fields>
      )}
      {!file && <CodeField label="Content" value={text} onChange={setText} />}
      <div className="flex gap-3">
        <Button word="Cancel" onClick={() => void navigate({ to: '/docker/volumes/$name', params: { name: volume }, search: { path: parent(before) || undefined } })} />
        <Button word="Save" submit disabled={path === '' || path.endsWith('/') || (old !== undefined && text === old) || propose.isPending} />
      </div>
    </form>
  )
}
