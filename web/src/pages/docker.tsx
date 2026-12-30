import { Link, useParams, useSearch } from '@tanstack/react-router'
import type { FormEvent, ReactNode } from 'react'
import { api, useCall } from '../api'
import type { Image } from '../gen/nodekeep/v1/docker_pb'
import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { Actions, Button, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { CodeField, Fields, FileField, SearchField, TextField } from '../ui/form'
import { bytes, count, sum, when } from '../ui/format'
import { Icon } from '../ui/icons'
import { useNotice } from '../ui/notice-context'
import { Load, LongName, Page, Section, Table, Tabs } from '../ui/parts'
import { sections } from '../ui/sections'
import { useForm } from '../ui/propose'
import { useShow } from '../ui/way-back'
import { ContainerName, ContainerStatus } from './container-name'
import { nameOfImage, shortName } from './docker-names'
import { Power } from './power'
import { finds, wordsOf } from './security-filter'
import { dockerTopics, useImages, useVolumes } from './use-docker'
import { useRunResult } from './use-run-result'
import { useVolumeSizes } from './use-volume-sizes'
import { useWorkloads } from './use-workloads'

function DockerPage({ actions, children }: { actions?: ReactNode; children: ReactNode }) {
  const { data } = useWorkloads()
  const strangers = data?.unmanaged.length ?? 0
  return (
    <Page title="Docker" text="What lies below your apps and the platform." actions={actions}>
      <Tabs label="Docker" tabs={sections.docker.tabs} counts={{ 'Not managed': strangers }} />
      {children}
    </Page>
  )
}

const needed = (image: Image) => image.containers.length > 0 || image.keptFor.length > 0

export function ImagesPage() {
  const { text = '' } = useSearch({ from: '/docker' })
  const show = useShow<{ text: string }>()
  const fits = finds(text)
  const images = useImages()
  const unused = images.data?.images.filter((image) => !needed(image)) ?? []
  return (
    <DockerPage actions={unused.length > 0 && <ChangeButton word="Clean up" subject="the images" change={{ case: 'cleanUp', value: { onlyImages: true } }} />}>
      <Load from={images}>
        {({ images }) => (
          <Section title={count(images.length, 'image')} note={unused.length > 0 && `Nobody needs ${unused.length}, which frees ${bytes(sum(unused.map((image) => Number(image.ownBytes))))}`} actions={<SearchField title="Find an image" value={text} onChange={(text) => show({ text: text || undefined })} />}>
            <Table
              label="Images"
              rows={images.filter((image) => fits(wordsOf(nameOfImage(image), ...image.names)))}
              rowKey={(image) => image.id}
              empty={text ? 'No image has this name.' : 'There is no image on this node.'}
              columns={[
                {
                  title: 'Image',
                  cell: (image) => (
                    <>
                      <LongName>{nameOfImage(image)}</LongName>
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
                        <ChangeButton compact word="Remove" subject={nameOfImage(image)} change={{ case: 'removeImage', value: { id: image.id } }} />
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

export function VolumesPage() {
  const { data: { sizes } = {} } = useVolumeSizes()
  const volumes = useVolumes()
  return (
    <DockerPage>
      <p className="text-muted max-w-[70ch] font-sans">Apps keep their data in volumes. The services of the platform use folders of the node instead, which the page of each of their containers shows.</p>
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
              { title: 'Size', cell: (volume) => sizes?.[volume.name] !== undefined && <span className="whitespace-nowrap">{bytes(sizes[volume.name] ?? 0)}</span> },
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
              { title: 'Container', cell: (container) => <ContainerName container={container} /> },
              { title: 'State', cell: (container) => <ContainerStatus container={container} /> },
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
  const files = useCall(['volume-files', name, folder], (signal) => api.listVolumeFiles({ volume: name, path: folder }, { signal }), { topics: dockerTopics })
  const folders = folder.split('/').filter(Boolean)
  return (
    <Page
      title={shortName(folders.at(-1) ?? name)}
      path={volumePath(name, folders).slice(0, -1)}
      text={files.data && (files.data.containers.length > 0 ? `Used by ${files.data.containers.join(', ')}` : 'Nobody uses it')}
      actions={<ButtonLink word="Add file" to="/docker/volumes/$name/file" params={{ name }} search={{ path: folder ? `${folder}/` : undefined }} />}
    >
      <Load from={files}>
        {({ files, more }) => (
          <>
            <Table
              label="Files"
              rows={files}
              rowKey={(file) => file.name}
              empty="It is empty."
              columns={[
                {
                  title: 'Name',
                  cell: (file) =>
                    file.folder ? (
                      <Link to="/docker/volumes/$name" params={{ name }} search={{ path: join(folder, file.name) }} className="link flex items-center gap-2 break-all">
                        <Icon name="folder" />
                        {file.name}
                      </Link>
                    ) : (
                      <span className="break-all">{file.name}</span>
                    ),
                },
                { title: 'Size', cell: (file) => !file.folder && <span className="whitespace-nowrap">{bytes(file.sizeBytes)}</span> },
                { title: 'Changed', wide: true, cell: (file) => file.changeTime && <span className="whitespace-nowrap">{when(file.changeTime)}</span> },
                {
                  title: '',
                  cell: (file) =>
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

/** The text of a file, and which version of the file has it. */
interface Opened {
  text: string
  version: string
}

/** Changes a text file that a run has shown, or adds a new file. */
export function VolumeFilePage() {
  const { name } = useParams({ from: '/docker/volumes/$name/file' })
  const { path = '', run } = useSearch({ from: '/docker/volumes/$name/file' })
  // The node forgets the text soon, so somebody who has changed it brings it back with the form.
  const { draft, change, savedBy } = useDraft('opened', { opened: undefined as Opened | undefined })
  const shown = useRunResult(draft.opened ? undefined : run, true)
  const opened = draft.opened ?? (shown.data && { text: shown.data.value, version: shown.data.version })
  const folders = parent(path).split('/').filter(Boolean)
  const title = run ? (path.split('/').at(-1) ?? path) : 'Add file'
  return (
    <Page title={title} path={volumePath(name, folders)} text="Nodekeep keeps a copy of what was there for 30 days.">
      {run && !opened ? <Load from={shown}>{() => null}</Load> : <FileEditor key={`${name} ${path} ${run}`} volume={name} path={path} opened={opened} onEdit={(changed) => change({ opened: changed ? opened : undefined })} savedBy={savedBy} />}
    </Page>
  )
}

interface FileEditorProps {
  volume: string
  path: string
  /** What is there. It is absent for a new file. */
  opened?: Opened
  onEdit: (changed: boolean) => void
  /** Says which run saves the file. */
  savedBy: (run: string) => void
}

function FileEditor({ volume, path: before, opened, onEdit, savedBy: openedBy }: FileEditorProps) {
  const notice = useNotice()
  const old = opened?.text
  const { draft, change, savedBy } = useDraft('file', { path: before, text: old ?? '', file: undefined as File | undefined })
  const { path, text, file } = draft
  const { propose, cancel } = useForm({ to: '/docker/volumes/$name', params: { name: volume }, search: { path: parent(before) || undefined } }, (run) => {
    savedBy(run)
    openedBy(run)
  })
  const save = async (event: FormEvent) => {
    event.preventDefault()
    // A text field turns the line endings of Windows into others.
    let content = new TextEncoder().encode(old?.includes('\r\n') ? text.replace(/\r?\n/g, '\r\n') : text)
    try {
      if (file) content = new Uint8Array(await file.arrayBuffer())
    } catch {
      notice(`${file?.name} has changed, or is gone. Choose it again.`)
      change({ file: undefined })
      return
    }
    propose.mutate({ case: 'changeFile', value: { volume, path, version: opened?.version, to: { case: 'content', value: content } } })
  }
  const edit = (text: string) => {
    change({ text })
    onEdit(text !== old)
  }
  const choose = (file: File | undefined) => {
    change({ file })
    if (file && (path === '' || path.endsWith('/'))) change({ path: path + file.name })
  }
  return (
    <form onSubmit={(event) => void save(event)} className="flex flex-col gap-6">
      {old === undefined && (
        <Fields>
          <TextField title="Path in the volume" value={path} onChange={(path) => change({ path })} placeholder="folder/settings.json" required />
          <FileField title="File from this computer" file={file} onChoose={choose} hint="At most 3 MB. Leave it empty to write a text below." />
        </Fields>
      )}
      {!file && <CodeField label="Content" value={text} onChange={edit} />}
      <div className="flex gap-3">
        <Button word="Cancel" onClick={cancel} />
        <Button word="Save" submit disabled={path === '' || path.endsWith('/') || (old !== undefined && text === old) || propose.isPending} />
      </div>
    </form>
  )
}
