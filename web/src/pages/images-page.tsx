import { useSearch } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { type Image, ImageRole, type ListImagesResponse } from '../gen/nodekeep/v1/docker_pb'
import { Actions, ChangeButton, Filters, LinkButton } from '../ui/action'
import { SearchField } from '../ui/form'
import { count, dayInText, exactBytes, listOf, sum } from '../ui/format'
import { Mark } from '../ui/mark'
import { EntryPage, Facts, Load, LongName } from '../ui/parts'
import { SpacePlate } from '../ui/space-plate'
import { type Column, type Group, Table } from '../ui/table'
import { FilterRow } from '../ui/table-parts'
import { useShow } from '../ui/way-back'
import { nameOfImage } from './docker-names'
import { goes, groupsOf, type Images, meaningOf, type RoleName, roles, roleTitle } from './images'
import { finds, wordsOf } from './security-filter'
import { useImages } from './use-docker'

export function ImagesPage() {
  const images = useImages()
  const some = images.data?.images.some(goes)
  return (
    <EntryPage
      entry="storage"
      tab="Images"
      text={images.data && <Summary of={images.data} />}
      actions={
        some && (
          <span data-frees>
            <ChangeButton word="Clean up" subject="the images" change={{ case: 'cleanUp', value: { onlyImages: true } }} />
          </span>
        )
      }
    >
      <Load from={images}>{(images) => <List of={images} />}</Load>
    </EntryPage>
  )
}

const withRole = (images: Image[], role: ImageRole) => images.filter((image) => image.role === role).length

function Summary({ of: { images, sizeBytes, oldBytes, unusedBytes } }: { of: ListImagesResponse }) {
  if (images.length === 0) return 'What Nodekeep downloads or builds to run your apps.'
  const old = withRole(images, ImageRole.OLD)
  const unused = withRole(images, ImageRole.UNUSED)
  const all = `${count(images.length, 'image')}, ${exactBytes(sizeBytes)}.`
  if (old + unused === 0) return `${all} There is nothing to clean up.`
  const what = [old > 0 && count(old, 'old version'), unused > 0 && `${unused} that nothing uses`].filter(Boolean).join(' and ')
  return `${all} Clean up frees ${exactBytes(oldBytes + unusedBytes)}: ${what}. It keeps what is in use, and one version back.`
}

/** How many groups are open at first. */
const openGroups = 3

function List({ of: { images, groups, sizeBytes, oldBytes, unusedBytes } }: { of: ListImagesResponse }) {
  const { text = '', role }: { text?: string; role?: RoleName } = useSearch({ from: '/storage/images' })
  const show = useShow<{ text: string; role: RoleName }>()
  const [all, setAll] = useState(false)
  const fits = finds(text)
  const leave = images.filter(goes).length
  const names = (Object.keys(roles) as RoleName[]).filter((name) => name === role || images.some((image) => image.role === roles[name].role))
  const wanted = images.filter((image) => (!role || image.role === roles[role].role) && fits(wordsOf(image.title, image.owner, ...image.names)))
  const isFiltered = text !== '' || role !== undefined
  const shown = groupsOf(groups, wanted)
  // One image that is in use is not what somebody looks for here.
  const quiet = isFiltered || all ? [] : shown.filter(({ images: [first, second] }) => first?.role === ImageRole.IN_USE && !second)
  const rest = quiet.length > 1 ? quiet : []
  const toGroup = ({ key, title, group, images }: Images, index: number): Group<Image> => ({
    key,
    title,
    note: !isFiltered && <Note size={Number(group.sizeBytes)} goes={Number(group.removableBytes)} images={images} />,
    rows: images,
    folded: !isFiltered && group.owner !== '' && (index >= openGroups || !images.some(goes)),
  })
  const lines = shown.filter((group) => !rest.includes(group)).map(toGroup)
  if (rest.length > 0) {
    const end = lines.findIndex(({ rows: [first] }) => first?.owner === '')
    lines.splice(end < 0 ? lines.length : end, 0, { key: 'rest', title: 'The rest', rows: [], line: <Rest groups={rest} onShow={() => setAll(true)} /> })
  }
  return (
    <>
      {images.length > 0 && (
        <SpacePlate
          title="Images"
          size={Number(sizeBytes)}
          stays={count(images.length - leave, 'image')}
          gone={[
            { title: count(withRole(images, ImageRole.OLD), 'old version'), size: Number(oldBytes) },
            { title: `${withRole(images, ImageRole.UNUSED)} not used`, size: Number(unusedBytes) },
          ]}
        />
      )}
      {images.length > 0 && (
        <FilterRow
          text={
            leave > 0 && (
              <>
                <b className="text-bone-1 font-semibold">{leave}</b> {leave === 1 ? 'goes' : 'go'} with Clean up, <b className="text-bone-1 font-semibold">{images.length - leave}</b> {images.length - leave === 1 ? 'stays' : 'stay'}.
              </>
            )
          }
        >
          <SearchField title="Find an image" value={text} onChange={(text) => show({ text: text || undefined })} />
          <Filters
            label="Role"
            filters={[{ title: 'All', count: images.length }, ...names.map((name) => ({ title: roles[name].title, count: withRole(images, roles[name].role) }))]}
            chosen={role ? names.indexOf(role) + 1 : 0}
            onChoose={(index) => show({ role: names[index - 1] })}
          />
        </FilterRow>
      )}
      <Table
        label="Images"
        groups={lines}
        rowKey={(image) => image.id}
        compact
        empty={isFiltered ? 'No image fits.' : 'There is no image on this node.'}
        columns={columns}
        detail={{ of: (image) => <Details of={image} />, label: (image) => `Details of ${nameOfImage(image)}` }}
      />
    </>
  )
}

/** What the images of an owner take, and what of it goes. */
function Note({ size, goes: freed, images }: { size: number; goes: number; images: Image[] }) {
  return (
    <>
      {count(images.length, 'image')}, {exactBytes(size)}
      {images.some(goes) && <span className="text-bone-2"> · {images.every(goes) ? 'all go' : `${exactBytes(freed)} go`}</span>}
    </>
  )
}

function Rest({ groups, onShow }: { groups: Images[]; onShow: () => void }) {
  return (
    <span className="text-bone-3 flex items-baseline gap-2.5 pl-0.5">
      <Mark kind="good" />
      <span>
        {groups.length} more have one image each, and it is in use: {listOf(groups.map(({ title }) => title))}. {exactBytes(sum(groups.map(({ group }) => Number(group.sizeBytes))))} together. <LinkButton onClick={onShow}>Show</LinkButton>
      </span>
    </span>
  )
}

/** What stays is quieter than what a clean-up takes. */
const Quiet = ({ of, className = '', children }: { of: Image; className?: string; children: ReactNode }) => <span className={`whitespace-nowrap ${goes(of) ? '' : 'text-bone-3'} ${className}`}>{children}</span>

const meanings = [
  ['In use', 'A container uses it. It stays.'],
  ['One back', 'The version before, so that Undo needs no download. It stays.'],
  ['Old version', 'Older than that. It goes.'],
  ['Not used', 'It belongs to nothing. It goes.'],
  ['Built here', 'No registry has it. It stays until you remove it.'],
]

const columns: Column<Image>[] = [
  {
    title: 'Image',
    width: 420,
    cell: (image) => (
      <>
        <LongName className={goes(image) ? '' : 'text-bone-3'}>{nameOfImage(image)}</LongName>
        {image.patched && <span className="type-small text-bone-3 ml-2">with newer packages</span>}
      </>
    ),
  },
  {
    title: 'Role',
    width: 170,
    hint: (
      <span className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1">
        {meanings.map(([role, text]) => (
          <span key={role} className="contents">
            <span className="text-bone-1 whitespace-nowrap">{role}</span>
            <span>{text}</span>
          </span>
        ))}
      </span>
    ),
    cell: (image) => (
      <Quiet of={image} className="inline-flex items-baseline gap-2">
        {image.role === ImageRole.IN_USE ? <Mark kind="good" /> : <span className="w-2 @max-[640px]:hidden" />}
        {roleTitle(image)}
      </Quiet>
    ),
  },
  { title: 'Size', width: 122, align: 'right', cell: (image) => <Quiet of={image}>{exactBytes(image.sizeBytes, 2)}</Quiet> },
  {
    title: 'Last used',
    width: 190,
    rank: 2,
    stack: 'fact',
    cell: (image) => (
      <Quiet of={image}>
        {image.role === ImageRole.IN_USE ? 'now' : image.lastUseTime ? dayInText(image.lastUseTime) : 'unknown'}
      </Quiet>
    ),
  },
  {
    title: '',
    width: 90,
    keep: true,
    cell: (image) => {
      const remove = <ChangeButton word="Remove" subject={nameOfImage(image)} change={{ case: 'removeImage', value: { id: image.id } }} />
      const builtHere = image.role === ImageRole.BUILT_HERE
      return (
        (goes(image) || builtHere) && (
          <Actions about={{ kind: SubjectKind.IMAGE, name: image.id }} of={nameOfImage(image)} more={builtHere && remove}>
            {goes(image) && remove}
          </Actions>
        )
      )
    },
  },
]

function Details({ of: image }: { of: Image }) {
  const facts: [string, ReactNode][] = [
    ['Digest', image.digest && <LongName>{image.digest}</LongName>],
    ['Signed by', listOf(image.signers)],
    ['Created', image.createTime && dayInText(image.createTime)],
    ['Used by', listOf(image.containers) || 'Nothing'],
    // Images share layers, so the removal of one frees less than its size.
    ['Removal frees', !image.containers.length && image.ownBytes < image.sizeBytes && exactBytes(image.ownBytes, 2)],
  ]
  return (
    <>
      <p className="type-sentence text-bone-2 pt-1">{meaningOf(image)}</p>
      <div className="-mt-3 max-w-[640px]">
        <Facts facts={facts.filter(([, value]) => value)} />
      </div>
    </>
  )
}
