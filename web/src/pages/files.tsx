import { useMutation } from '@tanstack/react-query'
import { Link, useSearch } from '@tanstack/react-router'
import { type DragEvent, type FormEvent, type ReactNode, useEffect, useState } from 'react'
import { api, messageOf } from '../api'
import { type FileApp, type FileEntry, FileKind, type ListFilePlacesResponse, type Upload } from '../gen/nodekeep/v1/file_pb'
import { Actions, Button, ButtonLink, ChangeButton, Slot } from '../ui/action'
import { useDraft } from '../ui/draft'
import { CheckBox, ChoiceField, SaveOrCancel, SearchField, TextField } from '../ui/form'
import { bytes, count, dayInText, sum, when } from '../ui/format'
import { Icon, type IconName } from '../ui/icons'
import { useNotice } from '../ui/notice-context'
import { Empty, EntryPage, Rows, Load, Note, Path, type Step, Table } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { openAddress } from '../ui/save-file'
import { useSettled } from '../ui/use-settled'
import { useWide } from '../ui/use-wide'
import { useShow } from '../ui/way-back'
import { chooseFiles, readDropped } from './dropped-files'
import { type At, isSame, isSamePlace, join, toAt, toPath } from './file-path'
import { appOf, diskOf, placeOfApp, stepsOf, usersText } from './file-places'
import { type Moving, setMoving, useMoving } from './moving'
import { UploadCards } from './upload-cards'
import { type Chosen, sameFile, uploads } from './uploads'
import { useAppSizes } from './use-app-sizes'
import { type Order, orders, useFilePlaces, useFiles } from './use-files'

/** All files of the disks and the apps. */
export function FilesPage() {
  const { app: name, volume, folder, path, order } = useSearch({ from: '/storage/files' })
  const places = useFilePlaces()
  const wide = useWide()
  const app = places.data?.apps.find((app) => app.name === name)
  const first = places.data && [...places.data.disks, ...places.data.apps.flatMap(({ places }) => places)].find(({ blocked }) => !blocked)?.path
  // A phone shows the places first, and has no space for the files of one below them.
  const at = volume || folder ? { volume, folder, path } : !name && wide && first ? toAt(first) : undefined
  if (at) return <Folder key={JSON.stringify(toPath(at))} at={at} places={places.data} order={order} />
  return (
    <FilesFrame places={places.data} app={name}>
      {name ? <Load from={places}>{() => (app ? <PlacesOfApp app={app} /> : <Empty>This app has no files here.</Empty>)}</Load> : !places.data && <Load from={places}>{() => null}</Load>}
    </FilesFrame>
  )
}

interface FrameProps {
  places?: ListFilePlacesResponse
  /** What the right side shows: a folder, or the places of an app. */
  at?: At
  app?: string
  actions?: ReactNode
  children: ReactNode
}

function FilesFrame({ places, at, app, actions, children }: FrameProps) {
  return (
    <EntryPage entry="storage" tab="Files" text="All files of your disks and your apps." actions={actions}>
      <div className="flex items-start gap-6">
        {places && (
          <div className={`w-full flex-none md:w-[215px] xl:w-[275px] ${at || app ? 'max-md:hidden' : ''}`}>
            <Places places={places} at={at} app={app} />
          </div>
        )}
        <div className={`flex min-w-0 flex-1 flex-col gap-3 ${at || app ? '' : places ? 'max-md:hidden' : ''}`}>{children}</div>
      </div>
    </EntryPage>
  )
}

function Places({ places, at, app }: { places: ListFilePlacesResponse; at?: At; app?: string }) {
  const { data } = useAppSizes()
  const chosen = app ?? (at && appOf(places, at)?.name)
  const sizeOf = (name: string) => sum((data?.sizes ?? []).filter((size) => size.app === name).map((size) => Number(size.filesBytes) + Number(size.databaseBytes)))
  return (
    <nav aria-label="Places" className="flex flex-col gap-4">
      <Group title="Disks">
        {places.disks.map(({ title, path, sizeBytes, blocked }) => (
          <PlaceLink key={title} icon="drum" title={title} to={path ? toAt(path) : {}} chosen={at !== undefined && path !== undefined && isSamePlace(toAt(path), at)} note={blocked ? 'not ready' : bytes(sizeBytes)} />
        ))}
      </Group>
      {places.apps.length > 0 && (
        <Group title="Apps">
          {places.apps.map((app) => (
            <PlaceLink key={app.name} icon="apps" title={app.title} to={placeOfApp(app)} chosen={app.name === chosen} note={sizeOf(app.name) > 0 ? bytes(sizeOf(app.name)) : ''} />
          ))}
        </Group>
      )}
    </nav>
  )
}

function Group({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-0.5">
      <h2 className="text-bone-3 px-2.5 pb-1 type-small">{title}</h2>
      {children}
    </div>
  )
}

function PlaceLink({ icon, title, to, chosen, note }: { icon: IconName; title: string; to: At & { app?: string }; chosen: boolean; note: string }) {
  return (
    <Link
      to="/storage/files"
      search={to}
      aria-current={chosen || undefined}
      // The router marks each link to this page, whatever place it shows.
      activeProps={{ 'aria-current': chosen || undefined }}
      className={`flex min-h-8 items-center gap-2 rounded-md px-2.5 max-md:min-h-11 ${chosen ? 'bg-ground-3 font-medium' : 'text-bone-2 hover:bg-ground-2'}`}
    >
      <Icon name={icon} className="text-bone-3" />
      <span className="min-w-0 flex-1 truncate">{title}</span>
      <span className="text-bone-3 type-small whitespace-nowrap">{note}</span>
    </Link>
  )
}

/** The way back to the places, which a phone does not show beside a folder. */
const allPlaces = { title: 'All places', link: { to: '/storage/files', search: {} } } as const

function PlacesOfApp({ app }: { app: FileApp }) {
  return (
    <>
      <div className="md:hidden">
        <Path steps={[allPlaces]}>{app.title}</Path>
      </div>
      <Rows>
        {app.places.map(({ title, path }) => (
          <div key={title} className="flex items-center gap-3.5 py-2.5">
            <Icon name="folder" className="text-bone-3" />
            <Link to="/storage/files" search={path ? toAt(path) : {}} className="link min-w-0 break-all max-md:py-1.5">
              {title}
            </Link>
          </div>
        ))}
      </Rows>
    </>
  )
}

/** Where a folder is, with the folder itself at the end. */
function Way({ steps }: { steps: Step[] }) {
  const here = steps.at(-1)?.title
  return (
    <>
      <div className="max-md:hidden">
        <Path steps={steps.slice(0, -1)}>{here}</Path>
      </div>
      <div className="md:hidden">
        <Path steps={[allPlaces, ...steps.slice(0, -1)]}>{here}</Path>
      </div>
    </>
  )
}

/** The files in one folder. */
function Folder({ at, places, order }: { at: At; places?: ListFilePlacesResponse; order?: Order }) {
  const [typed, setTyped] = useState('')
  const [limit, setLimit] = useState(500)
  const text = useSettled(typed)
  const disk = diskOf(places, at)
  const files = useFiles(disk?.blocked ? undefined : at, order, text, limit)
  const show = useShow<{ order: Order }>()
  // Whoever comes back after a run that has failed finds what they have chosen.
  const { draft, change, savedBy } = useDraft('files', { chosen: [] as string[], form: undefined as 'folder' | 'name' | undefined, name: '' })
  const propose = usePropose(undefined, savedBy, draft.form === 'folder' ? 'Add folder' : 'Rename')
  const { title = '', total = 0, locked = '', users = [], uploads: begun = [], database } = files.data ?? {}
  const rows = files.data?.files ?? []
  const chosen = draft.chosen.filter((name) => rows.some((file) => file.name === name))
  const steps = stepsOf(places, at)
  const free = files.data !== undefined && !locked
  const where = join(title, at.path ?? '')
  const add = useAdd(at, where)
  const goOn = (upload: Upload) => void chooseFiles(false).then((files) => add(files, upload))
  const used = usersText(users, appOf(places, at)?.title)
  const choose = (name: string, on: boolean) => change({ chosen: on ? [...chosen, name] : chosen.filter((other) => other !== name) })
  const save = (event: FormEvent) => {
    event.preventDefault()
    const name = draft.name.trim()
    propose.mutate(
      draft.form === 'folder'
        ? { case: 'addFolder', value: { folder: toPath({ ...at, path: join(at.path, name) }) } }
        : { case: 'moveFiles', value: { from: toPath(at), names: chosen, to: toPath(at), name } },
    )
  }
  const form = draft.form === 'name' && chosen.length !== 1 ? undefined : draft.form
  if (disk?.blocked) {
    return (
      <FilesFrame places={places} at={at}>
        <Way steps={steps} />
        <Note title={`${disk.title} cannot be used right now`} action={<ButtonLink word="Show" label="Show the disks" to="/storage" />}>
          {disk.blocked}
        </Note>
      </FilesFrame>
    )
  }
  return (
    <FilesFrame
      places={places}
      at={at}
      actions={
        free && (
          <>
            <Button word="Add folder" onClick={() => change({ form: 'folder', name: '' })} />
            <Button word="Add file" onClick={() => void chooseFiles(false).then(add)} />
          </>
        )
      }
    >
      <DropZone onDrop={free ? add : undefined}>
        <div className="flex flex-wrap items-center gap-x-6 gap-y-1">
          <Way steps={steps} />
          {used && <p className="text-bone-3 md:ml-auto">{used}</p>}
        </div>
        <MoveHere at={at} free={free} />
        {locked && (
          <Note
            mark="none"
            title="You can only look here, and download"
            action={database && <ChangeButton word="Stop" subject={database.container} change={{ case: 'stop', value: { workload: database.workload, container: database.container } }} />}
          >
            {locked}
          </Note>
        )}
        <UploadCards at={at} begun={begun} again={goOn} />
        <Load from={files}>
          {() => (
            <>
              {form ? (
                <form onSubmit={save} className="flex flex-wrap items-end gap-x-5 gap-y-3">
                  <div className="min-w-0 flex-1 basis-60">
                    <TextField title={form === 'folder' ? 'Name of the new folder' : `New name for ${chosen[0]}`} value={draft.name} onChange={(name) => change({ name })} required autoFocus />
                  </div>
                  <SaveOrCancel
                    word={form === 'folder' ? 'Add folder' : 'Rename'}
                    cancel={() => change({ form: undefined, name: '' })}
                    disabled={draft.name.trim() === '' || (form === 'name' && draft.name === chosen[0])}
                    pending={propose.isPending}
                  />
                </form>
              ) : (
                (total > 0 || typed) && (
                  <Slot beside className={`flex min-h-[46px] flex-wrap items-center gap-x-4 gap-y-3 ${chosen.length > 0 ? 'raised px-3 py-1.5' : ''}`}>
                    <CheckBox label="Choose all" checked={chosen.length > 0 && chosen.length === rows.length} some={chosen.length > 0 && chosen.length < rows.length} onChange={(all) => change({ chosen: all ? rows.map(({ name }) => name) : [] })} />
                    {chosen.length > 0 ? (
                      <Chosen
                        savedBy={savedBy}
                        names={chosen}
                        free={free}
                        at={at}
                        onRename={() => change({ form: 'name', name: chosen[0] ?? '' })}
                        onMove={() => {
                          setMoving({ from: at, title: where, names: chosen })
                          change({ chosen: [] })
                        }}
                      />
                    ) : (
                      <div className="flex min-w-0 flex-1 gap-3 md:ml-auto md:max-w-md">
                        <SearchField title="Find a file" value={typed} onChange={setTyped} />
                        <ChoiceField title="Order" none="By name" value={order} onChange={(order) => show({ order: order as Order | undefined })} groups={[['', Object.entries(orders).map(([key, { title }]) => [key, title])]]} />
                      </div>
                    )}
                  </Slot>
                )
              )}
              <FileTable at={at} files={rows} chosen={chosen} onChoose={choose} empty={text ? 'Nothing in this folder has this name.' : 'It is empty.'} more={total > rows.length && limit < maxShown ? () => setLimit(limit * 4) : undefined} />
              {total > rows.length && limit >= maxShown && <p className="type-sentence text-bone-2">There are {count(total, 'file')}. Search for a name to find the others.</p>}
            </>
          )}
        </Load>
        {free && <DropHere at={at} onAdd={add} />}
      </DropZone>
    </FilesFrame>
  )
}

/** The node never returns more files at once. */
const maxShown = 10_000

/** Adds files to a folder, or goes on with one of which a part is there. It says what does not work. */
function useAdd(at: At, title: string) {
  const notice = useNotice()
  const begin = async (files: Chosen[], begun?: Upload) => uploads.add(at, title, begun ? sameFile(begun, files) : files)
  return (files: Chosen[], begun?: Upload) => void begin(files, begun).catch((error: unknown) => notice(messageOf(error)))
}

interface ChosenProps {
  names: string[]
  at: At
  free: boolean
  onRename: () => void
  onMove: () => void
  savedBy: (run: string) => void
}

/** What somebody can do with the files that they have chosen. */
function Chosen({ names, at, free, onRename, onMove, savedBy }: ChosenProps) {
  const remove = usePropose(undefined, savedBy, 'Remove')
  const notice = useNotice()
  const download = useMutation({
    mutationFn: () => api.prepareDownload({ folder: toPath(at), names }),
    onSuccess: ({ address }) => openAddress(`/api${address}`),
    onError: (error) => notice(messageOf(error)),
  })
  return (
    <>
      <span className="whitespace-nowrap">{names.length} selected</span>
      <div className="ml-auto flex flex-wrap gap-3 max-md:w-full max-md:gap-2">
        <Button word="Download" disabled={download.isPending} onClick={() => download.mutate()} />
        {free && (
          <>
            <Button word="Rename" disabled={names.length > 1} onClick={onRename} />
            <Button word="Move" onClick={onMove} />
            <Button word="Remove" disabled={remove.isPending} onClick={() => remove.mutate({ case: 'removeFiles', value: { from: toPath(at), names } })} />
          </>
        )}
      </div>
    </>
  )
}

/** The files that somebody moves, until they open the folder where these belong. */
function MoveHere({ at, free }: { at: At; free: boolean }) {
  const moving = useMoving()
  const propose = usePropose(undefined, () => setMoving(undefined), 'Move')
  if (!moving) return null
  const move = ({ from, names }: Moving) => propose.mutate({ case: 'moveFiles', value: { from: toPath(from), names, to: toPath(at) } })
  return (
    <Note
      mark="better"
      title={`Move ${moving.names.length === 1 ? moving.names[0] : `${moving.names.length} files and folders`}`}
      action={
        <>
          <Button word="Move" kind="filled" disabled={!free || isSame(moving.from, at) || propose.isPending} onClick={() => move(moving)} />
          <Button word="Cancel" onClick={() => setMoving(undefined)} />
        </>
      }
    >
      From {moving.title}. Open the folder where it belongs.
    </Note>
  )
}

interface FileTableProps {
  at: At
  files: FileEntry[]
  chosen: string[]
  onChoose: (name: string, on: boolean) => void
  empty: string
  more?: () => void
}

function FileTable({ at, files, chosen, onChoose, empty, more }: FileTableProps) {
  const taken = new Set(chosen)
  const path = (file: FileEntry) => ({ ...at, path: join(at.path, file.name) })
  return (
    <Table
      label="Files"
      rows={files}
      rowKey={(file) => file.name}
      empty={empty}
      more={more}
      columns={[
        {
          title: 'Name',
          cell: (file) => (
            <span className="flex items-start gap-3 [&>input]:mt-0.5 [&>svg]:mt-0.5">
              <CheckBox label={`Choose ${file.name}`} checked={taken.has(file.name)} onChange={(on) => onChoose(file.name, on)} />
              <Icon name={icons[file.kind] ?? 'page'} className="text-bone-3" />
              <span className="min-w-0">
                {file.kind === FileKind.FOLDER ? (
                  <Link to="/storage/files" search={path(file)} className="link break-all max-md:py-1.5">
                    {file.name}
                  </Link>
                ) : (
                  <span className="break-all">{file.name}</span>
                )}
                {strange[file.kind] && <span className="second-line">{strange[file.kind]}</span>}
                <span className="text-bone-3 block md:hidden">{[sizeText(file), changedText(file)].filter(Boolean).join(', ')}</span>
              </span>
            </span>
          ),
        },
        { title: 'Size', wide: true, cell: (file) => <span className="whitespace-nowrap">{sizeText(file)}</span> },
        { title: 'Changed', wide: true, cell: (file) => <span className="whitespace-nowrap">{changedText(file)}</span> },
        {
          title: '',
          cell: (file) =>
            file.text && (
              <Actions>
                <ChangeButton word="Show" subject={file.name} change={{ case: 'showFile', value: toPath(path(file)) }} />
              </Actions>
            ),
        },
      ]}
    />
  )
}

const sizeText = (file: FileEntry) => (file.kind === FileKind.FILE ? bytes(file.sizeBytes) : '')

/** The time matters only today. */
const changedText = ({ changeTime }: FileEntry) => changeTime && (dayInText(changeTime) === 'today' ? when(changeTime) : dayInText(changeTime))

const icons: Partial<Record<FileKind, IconName>> = { [FileKind.FOLDER]: 'folder', [FileKind.LINK]: 'out' }

/** What to say about what is no file, because Nodekeep does not open it. */
const strange: Partial<Record<FileKind, string>> = { [FileKind.LINK]: 'A link to somewhere else', [FileKind.OTHER]: 'Not a usual file' }

/** Takes files that somebody drops anywhere on it. */
function DropZone({ onDrop, children }: { onDrop?: (files: Chosen[]) => void; children: ReactNode }) {
  const notice = useNotice()
  const [over, setOver] = useState(false)
  // A file that somebody drops beside it would open instead of the page.
  useEffect(() => {
    const listening = new AbortController()
    for (const event of ['dragover', 'drop'] as const) window.addEventListener(event, (event) => event.preventDefault(), listening)
    return () => listening.abort()
  }, [])
  const drop = (event: DragEvent) => {
    setOver(false)
    if (onDrop) void readDropped(event.dataTransfer.items).then(onDrop).catch(() => notice('Your browser cannot read these files.'))
  }
  const leave = (event: DragEvent) => {
    if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setOver(false)
  }
  return (
    <div data-over={over || undefined} onDragEnter={(event) => setOver(onDrop !== undefined && event.dataTransfer.types.includes('Files'))} onDragLeave={leave} onDrop={drop} className="group/drop flex min-w-0 flex-col gap-3">
      {children}
    </div>
  )
}

function DropHere({ at, onAdd }: { at: At; onAdd: (files: Chosen[]) => void }) {
  return (
    <div className="border-edge group-data-over/drop:border-ice group-data-over/drop:bg-ground-2 flex flex-wrap items-center justify-center gap-x-5 gap-y-3 rounded-lg border border-dashed px-4 py-3">
      <p className="type-sentence text-bone-2">
        <span className="max-md:hidden">Drop files or whole folders here. They can have any size.</span>
        <span className="md:hidden">Files can have any size.</span>
      </p>
      <div className="flex gap-2">
        <Button word="Choose folder" onClick={() => void chooseFiles(true).then(onAdd)} />
        <ButtonLink word="Write text" to="/storage/files/text" search={{ ...at, path: at.path ? `${at.path}/` : undefined }} />
      </div>
    </div>
  )
}
