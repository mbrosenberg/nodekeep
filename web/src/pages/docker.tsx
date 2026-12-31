import { Link, useSearch } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import type { Image } from '../gen/nodekeep/v1/docker_pb'
import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { SearchField } from '../ui/form'
import { bytes, count, sum, when } from '../ui/format'
import { Load, LongName, Page, Section, Table, Tabs } from '../ui/parts'
import { sections } from '../ui/sections'
import { useShow } from '../ui/way-back'
import { ContainerName, ContainerStatus } from './container-name'
import { nameOfImage, shortName } from './docker-names'
import { Power } from './power'
import { finds, wordsOf } from './security-filter'
import { useImages, useVolumes } from './use-docker'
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
                    <Link to="/files" search={{ volume: volume.name }} className="link break-all">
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
