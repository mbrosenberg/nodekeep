import { Link, useSearch } from '@tanstack/react-router'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Image } from '../gen/nodekeep/v1/docker_pb'
import { Actions, ChangeButton } from '../ui/action'
import { SearchField } from '../ui/form'
import { bytes, count, sum, when } from '../ui/format'
import { EntryPage, Load, LongName, Section } from '../ui/parts'
import { Table } from '../ui/table'
import { useShow } from '../ui/way-back'
import { nameOfImage, shortName } from './docker-names'
import { finds, wordsOf } from './security-filter'
import { useImages, useVolumes } from './use-docker'
import { useVolumeSizes } from './use-volume-sizes'

const needed = (image: Image) => image.containers.length > 0 || image.keptFor.length > 0

export function ImagesPage() {
  const { text = '' } = useSearch({ from: '/storage/images' })
  const show = useShow<{ text: string }>()
  const fits = finds(text)
  const images = useImages()
  const unused = images.data?.images.filter((image) => !needed(image)) ?? []
  return (
    <EntryPage entry="storage" tab="Images" text="What Nodekeep has downloaded or built to run your apps." actions={unused.length > 0 && <ChangeButton word="Clean up" subject="the images" change={{ case: 'cleanUp', value: { onlyImages: true } }} />}>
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
                      {image.names.length === 0 && <span className="second-line">A newer one has its name now</span>}
                    </>
                  ),
                },
                {
                  title: 'Used by',
                  cell: (image) =>
                    image.containers.length > 0 ? (
                      image.containers.join(', ')
                    ) : (
                      <span className="text-bone-3">{image.keptFor.length > 0 ? `kept for ${image.keptFor.join(', ')} to go back` : 'nobody'}</span>
                    ),
                },
                { title: 'Size', cell: (image) => <span className="whitespace-nowrap">{bytes(image.sizeBytes)}</span> },
                { title: 'Created', rank: 3, cell: (image) => image.createTime && <span className="whitespace-nowrap">{when(image.createTime)}</span> },
                {
                  title: '',
                  cell: (image) =>
                    image.containers.length === 0 && (
                      <Actions about={{ kind: SubjectKind.IMAGE, name: image.id }}>
                        <ChangeButton word="Remove" subject={nameOfImage(image)} change={{ case: 'removeImage', value: { id: image.id } }} />
                      </Actions>
                    ),
                },
              ]}
            />
          </Section>
        )}
      </Load>
    </EntryPage>
  )
}

export function VolumesPage() {
  const { data: { sizes } = {} } = useVolumeSizes()
  const volumes = useVolumes()
  return (
    <EntryPage entry="storage" tab="Volumes" text="Where apps keep their data. The services of the platform use folders of the node instead, which the page of each of their containers shows.">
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
                    <Link to="/storage/files" search={{ volume: volume.name }} className="link break-all">
                      {shortName(volume.name)}
                    </Link>
                  ) : (
                    shortName(volume.name)
                  ),
              },
              { title: 'App', cell: (volume) => volume.app },
              { title: 'Used by', rank: 3, cell: (volume) => volume.containers.join(', ') || <span className="text-bone-3">nobody</span> },
              { title: 'Size', cell: (volume) => sizes?.[volume.name] !== undefined && <span className="whitespace-nowrap">{bytes(sizes[volume.name] ?? 0)}</span> },
              {
                title: '',
                cell: (volume) =>
                  volume.containers.length === 0 && (
                    <Actions about={{ kind: SubjectKind.VOLUME, name: volume.name }}>
                      <ChangeButton word="Remove" subject={shortName(volume.name)} change={{ case: 'removeVolume', value: { name: volume.name } }} />
                    </Actions>
                  ),
              },
            ]}
          />
        )}
      </Load>
    </EntryPage>
  )
}
