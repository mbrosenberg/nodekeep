import { useMutation } from '@tanstack/react-query'
import { Link, useNavigate, useRouter, useSearch } from '@tanstack/react-router'
import { type DragEvent, type FormEvent, type ReactNode, useEffect, useId, useState } from 'react'
import { api, messageOf } from '../api'
import { RunStatus } from '../gen/nodekeep/v1/change_pb'
import { type FileApp, type FileEntry, FileKind, type ListFilePlacesResponse, type Upload } from '../gen/nodekeep/v1/file_pb'
import { Actions, Button, ButtonLink, ChangeButton, LinkButton, Slot } from '../ui/action'
import { useDraft } from '../ui/draft'
import { ChoiceField, SaveOrCancel, SearchField, TextField } from '../ui/form'
import { bytes, count, dayInText, sum, when } from '../ui/format'
import { Icon, type IconName } from '../ui/icons'
import { Menu } from '../ui/menu'
import { useNotice } from '../ui/notice-context'
import { Empty, EntryPage, Load, Note, Path, Rows } from '../ui/parts'
import { showInPanel } from '../ui/panel-state'
import { start, usePropose, useTell } from '../ui/propose'
import { SlotContext } from '../ui/receipts'
import { RowContext } from '../ui/row-context'
import { openAddress } from '../ui/save-file'
import { Table } from '../ui/table'
import { Chosen } from '../ui/table-parts'
import { useSettled } from '../ui/use-settled'
import { useShow } from '../ui/way-back'
import { waitFor } from '../watch-run'
import { chooseFiles, readDropped } from './dropped-files'
import { type At, isSame, isSamePlace, join, toAt, toPath } from './file-path'
import { appOf, diskOf, placeOfApp, stepsOf, usersText } from './file-places'
import { type Moving, setMoving, useMoving } from './moving'
import { LiveUploads, StuckUploads } from './upload-cards'
import { type Chosen as ChosenFile, sameFile, uploads } from './uploads'
import { useAppSizes } from './use-app-sizes'
import { type Order, orders, useFilePlaces, useFiles, useFolderSizes } from './use-files'

/** All files of the disks and the apps. */
export function FilesPage() {
  const { app: name, volume, folder, path, order } = useSearch({ from: '/storage/files' })
  const places = useFilePlaces()
  const app = places.data?.apps.find((app) => app.name === name)
  const first = places.data && [...places.data.disks, ...places.data.apps.flatMap(({ places }) => places)].find(({ blocked }) => !blocked)?.path
  const at = volume || folder ? { volume, folder, path } : !name && first ? toAt(first) : undefined
  if (at) return <Folder key={JSON.stringify(toPath(at))} at={at} places={places.data} order={order} />
  return (
    <FilesFrame places={places.data} app={name}>
      <Load from={places}>{() => (app ? <PlacesOfApp app={app} /> : <Empty>{name ? 'This app has no files here.' : 'There is no place for files on this node.'}</Empty>)}</Load>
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
    <EntryPage entry="storage" tab="Files" text="Every disk and every app, in one place." actions={actions}>
      <div className="flex items-start gap-8 max-xl:flex-col max-xl:gap-4">
        {places && (
          <>
            <div className="w-60 flex-none max-xl:hidden">
              <Places places={places} at={at} app={app} />
            </div>
            <div className="w-full sm:w-60 xl:hidden">
              <PlaceChoice places={places} at={at} app={app} />
            </div>
          </>
        )}
        <div className="flex w-full min-w-0 flex-1 flex-col gap-3">{children}</div>
      </div>
    </EntryPage>
  )
}

/** The places in one field, where there is no space for them next to the files. */
function PlaceChoice({ places, at, app }: { places: ListFilePlacesResponse; at?: At; app?: string }) {
  const navigate = useNavigate()
  const keyOf = (to: At & { app?: string }) => JSON.stringify([to.volume, to.folder, to.app])
  const disks = places.disks.flatMap(({ title, path }) => (path ? [{ title, to: toAt(path) }] : []))
  const apps = places.apps.map((app) => ({ name: app.name, title: app.title, to: placeOfApp(app) }))
  const chosen = disks.find(({ to }) => at && isSamePlace(to, at)) ?? apps.find(({ name }) => name === (app ?? (at && appOf(places, at)?.name)))
  const options = (list: { title: string; to: At & { app?: string } }[]) => list.map(({ title, to }): [string, string] => [keyOf(to), title])
  return (
    <ChoiceField
      title="Place"
      none="Choose a place"
      value={chosen && keyOf(chosen.to)}
      onChange={(key) => void navigate({ to: '/storage/files', search: [...disks, ...apps].find(({ to }) => keyOf(to) === key)?.to ?? {} })}
      groups={[
        ['Disks', options(disks)],
        ['Apps', options(apps)],
      ]}
    />
  )
}

function Places({ places, at, app }: { places: ListFilePlacesResponse; at?: At; app?: string }) {
  const { data } = useAppSizes()
  const chosen = app ?? (at && appOf(places, at)?.name)
  const sizeOf = (name: string) => sum((data?.sizes ?? []).filter((size) => size.app === name).map((size) => Number(size.filesBytes) + Number(size.databaseBytes)))
  return (
    <nav aria-label="Places" className="flex flex-col gap-4">
      <Group title="Disks">
        {places.disks.map(({ title, path, usedBytes, blocked }) => (
          <PlaceLink key={title} icon="drum" title={title} to={path ? toAt(path) : {}} chosen={at !== undefined && path !== undefined && isSamePlace(toAt(path), at)} note={blocked ? 'not ready' : usedBytes > 0n ? bytes(usedBytes) : ''} />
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
      className={`flex min-h-8 max-md:min-h-10 items-center gap-2 rounded-md px-2.5 ${chosen ? 'bg-ground-3 font-medium' : 'text-bone-2 hover:bg-ground-2'}`}
    >
      <Icon name={icon} className="text-bone-3" />
      <span className="min-w-0 flex-1 truncate">{title}</span>
      <span className="text-bone-3 type-small whitespace-nowrap">{note}</span>
    </Link>
  )
}

function PlacesOfApp({ app }: { app: FileApp }) {
  return (
    <Rows>
      {app.places.map(({ title, path }) => (
        <div key={title} className="flex items-center gap-3.5 py-2.5">
          <Icon name="folder" className="text-bone-3" />
          <Link to="/storage/files" search={path ? toAt(path) : {}} className="link target min-w-0 break-all max-md:py-1.5">
            {title}
          </Link>
        </div>
      ))}
    </Rows>
  )
}

interface FolderProps {
  at: At
  places?: ListFilePlacesResponse
  order?: Order
}

/** One folder. Whatever somebody does with its files, also from a row, is seen in the bar above them. */
function Folder(props: FolderProps) {
  const bar = useId()
  return (
    <SlotContext value={bar}>
      <FolderView {...props} bar={bar} />
    </SlotContext>
  )
}

function FolderView({ at, places, order, bar }: FolderProps & { bar: string }) {
  const [typed, setTyped] = useState('')
  const [limit, setLimit] = useState(500)
  const text = useSettled(typed)
  const disk = diskOf(places, at)
  const files = useFiles(disk?.blocked ? undefined : at, order, text, limit)
  const show = useShow<{ order: Order }>()
  // Whoever comes back after a run that has failed finds what they have chosen.
  const { draft, change, savedBy } = useDraft('files', { chosen: [] as string[], form: undefined as 'folder' | 'name' | undefined, renamed: '', name: '' })
  const { form, renamed } = draft
  const propose = usePropose(undefined, savedBy, form === 'folder' ? 'Add folder' : 'Rename')
  const remove = usePropose(undefined, savedBy, 'Remove')
  const download = useDownload(at)
  const { title = '', total = 0, locked = '', users = [], uploads: begun = [], database } = files.data ?? {}
  const rows = files.data?.files ?? []
  const chosen = draft.chosen.filter((name) => rows.some((file) => file.name === name))
  const steps = stepsOf(places, at)
  const way = (
    <div className="[&_nav]:type-mono [&_nav]:m-0 mr-auto min-w-0">
      <Path steps={steps.slice(0, -1)}>{steps.at(-1)?.title}</Path>
    </div>
  )
  const free = files.data !== undefined && !locked
  const where = join(title, at.path ?? '')
  const add = useAdd(at, where)
  const goOn = (upload: Upload) => void chooseFiles(false).then((files) => add(files, upload))
  const used = usersText(users, appOf(places, at)?.title)
  const save = (event: FormEvent) => {
    event.preventDefault()
    const name = draft.name.trim()
    propose.mutate(
      form === 'folder'
        ? { case: 'addFolder', value: { folder: toPath({ ...at, path: join(at.path, name) }) } }
        : { case: 'moveFiles', value: { from: toPath(at), names: [renamed], to: toPath(at), name } },
    )
  }
  const doings: Doings = {
    free,
    move: (names) => {
      setMoving({ from: at, title: where, names })
      change({ chosen: [] })
    },
    download: (names) => download.mutate(names),
    rename: (name) => change({ form: 'name', renamed: name, name }),
    remove: (names) => remove.mutate({ case: 'removeFiles', value: { from: toPath(at), names } }),
  }
  if (disk?.blocked) {
    return (
      <FilesFrame places={places} at={at}>
        {way}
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
            <Menu label="this folder">
              <ButtonLink word="Write text" to="/storage/files/text" search={{ ...at, path: at.path ? `${at.path}/` : undefined }} />
              <Button word="Choose folder" onClick={() => void chooseFiles(true).then(add)} />
            </Menu>
          </>
        )
      }
    >
      <DropZone onDrop={free ? add : undefined}>
        <div className="flex min-h-9 flex-wrap items-center gap-x-6 gap-y-3">
          {way}
          <RowContext value={chosen.length > 0}>
            <Slot id={bar} className="flex flex-wrap items-center gap-2 max-sm:w-full md:[&_input]:min-h-8 md:[&_input]:py-1 md:[&_select]:min-h-8 md:[&_select]:py-1 [&_[data-search]]:sm:w-55 [&_[data-search]]:max-sm:flex-1 [&_select]:w-auto">
              {chosen.length > 0 ? (
                <ChosenFiles names={chosen} doings={doings} onClear={() => change({ chosen: [] })} busy={remove.isPending || download.isPending} />
              ) : (
                (total > 0 || typed !== '') && (
                  <>
                    <SearchField title="Find a file" value={typed} onChange={setTyped} />
                    <ChoiceField title="Order" none="By name" value={order} onChange={(order) => show({ order: order as Order | undefined })} groups={[['', Object.entries(orders).map(([key, { title }]) => [key, title])]]} />
                  </>
                )
              )}
            </Slot>
          </RowContext>
        </div>
        {used && <p className="text-bone-3">{used}</p>}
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
        <StuckUploads at={at} begun={begun} again={goOn} />
        <Load from={files}>
          {() => (
            <>
              {form && (
                <form onSubmit={save} className="flex flex-wrap items-end gap-x-5 gap-y-3">
                  <div className="min-w-0 flex-1 basis-60">
                    <TextField title={form === 'folder' ? 'Name of the new folder' : `New name for ${renamed}`} value={draft.name} onChange={(name) => change({ name })} required autoFocus />
                  </div>
                  <SaveOrCancel
                    word={form === 'folder' ? 'Add folder' : 'Rename'}
                    cancel={() => change({ form: undefined, name: '' })}
                    disabled={draft.name.trim() === '' || (form === 'name' && draft.name === renamed)}
                    pending={propose.isPending}
                  />
                </form>
              )}
              <div className="outline-ice rounded-sm outline-offset-4 group-data-over/drop:outline-2">
                <FileTable at={at} files={rows} chosen={chosen} onChoose={(chosen) => change({ chosen })} doings={doings} empty={text ? 'Nothing in this folder has this name.' : 'It is empty.'} more={total > rows.length && limit < maxShown ? () => setLimit(limit * 4) : undefined} />
              </div>
              {total > rows.length && limit >= maxShown && <p className="type-sentence text-bone-2">There are {count(total, 'file')}. Search for a name to find the others.</p>}
            </>
          )}
        </Load>
        {free && (
          <LiveUploads at={at}>
            <p className="type-small text-bone-3">
              <span className="text-bone-1 hidden group-data-over/drop:inline">
                Drop to add to <span className="type-mono-small">{where}</span>
              </span>
              <span className="group-data-over/drop:hidden">
                <span className="max-md:hidden">Drop files or whole folders anywhere on this list. They</span>
                <span className="md:hidden">Files</span> can have any size.
              </span>
            </p>
          </LiveUploads>
        )}
      </DropZone>
    </FilesFrame>
  )
}

/** The node never returns more files at once. */
const maxShown = 10_000

/** Adds files to a folder, or goes on with one of which a part is there. It says what does not work. */
function useAdd(at: At, title: string) {
  const notice = useNotice()
  const begin = async (files: ChosenFile[], begun?: Upload) => uploads.add(at, title, begun ? sameFile(begun, files) : files)
  return (files: ChosenFile[], begun?: Upload) => void begin(files, begun).catch((error: unknown) => notice(messageOf(error)))
}

/** Lets the browser load files, or a folder as an archive. */
function useDownload(at: At) {
  const notice = useNotice()
  return useMutation({
    mutationFn: (names: string[]) => api.prepareDownload({ folder: toPath(at), names }),
    onSuccess: ({ address }) => openAddress(`/api${address}`),
    onError: (error) => notice(messageOf(error)),
  })
}

/** Opens a text file in the editor, or in the panel if nobody can change it here. The history has who has looked at it. */
function useOpenText(free: boolean) {
  const router = useRouter()
  const show = usePropose(undefined, undefined, 'Show')
  const edit = useMutation({
    mutationFn: async (at: At) => {
      const { run } = await start({ change: { change: { case: 'showFile', value: toPath(at) } } })
      return waitFor(run.id)
    },
    onSuccess: ({ id, status }, at) => (status === RunStatus.SUCCEEDED ? router.navigate({ to: '/storage/files/text', search: { ...at, shown: id } }) : showInPanel(router, id)),
    onError: useTell(),
  })
  return { isPending: show.isPending || edit.isPending, open: (at: At) => (free ? edit.mutate(at) : show.mutate({ case: 'showFile', value: toPath(at) })) }
}

/** What somebody can do with files of a folder. */
interface Doings {
  /** Whether somebody can change them. Otherwise they can only look and download. */
  free: boolean
  move: (names: string[]) => void
  download: (names: string[]) => void
  rename: (name: string) => void
  remove: (names: string[]) => void
}

/** The files that somebody has chosen, with what they can do with them. */
function ChosenFiles({ names, doings: { free, move, download, remove }, busy, onClear }: { names: string[]; doings: Doings; busy: boolean; onClear: () => void }) {
  return (
    <Chosen count={names.length} onClear={onClear}>
      {free && <Button word="Move" onClick={() => move(names)} />}
      <Button word="Download" kind="plain" busy={busy} onClick={() => download(names)} />
      {free && <Button word="Remove" kind="plain" busy={busy} onClick={() => remove(names)} />}
    </Chosen>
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
          <Button word="Move" kind="filled" disabled={!free || isSame(moving.from, at)} busy={propose.isPending} onClick={() => move(moving)} />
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
  onChoose: (names: string[]) => void
  doings: Doings
  empty: string
  more?: () => void
}

function FileTable({ at, files, chosen, onChoose, doings: { free, move, download, rename, remove }, empty, more }: FileTableProps) {
  const { sizes = {} } = useFolderSizes(at, files.filter(({ kind }) => kind === FileKind.FOLDER).map(({ name }) => name)).data ?? {}
  const text = useOpenText(free)
  const path = (file: FileEntry) => ({ ...at, path: join(at.path, file.name) })
  const sizeOf = ({ kind, name, sizeBytes }: FileEntry) => (kind === FileKind.FILE ? sizeBytes : kind === FileKind.FOLDER ? sizes[name] : undefined)
  return (
    <Table
      label="Files"
      rows={files}
      rowKey={(file) => file.name}
      empty={empty}
      more={more}
      compact
      choice={{ chosen, onChoose, label: (file) => file.name }}
      columns={[
        {
          title: 'Name',
          width: 460,
          cell: (file) => (
            <span className="type-mono relative block pl-6 break-all">
              <Icon name={icons[file.kind] ?? 'page'} className="text-bone-3 absolute top-0.5 left-0" />
              {file.kind === FileKind.FOLDER ? (
                <Link to="/storage/files" search={path(file)} className="target underline-offset-3 hover:underline max-md:py-1.5">
                  {file.name}
                </Link>
              ) : file.text ? (
                <LinkButton className="decoration-transparent" aria-disabled={text.isPending || undefined} onClick={() => text.isPending || text.open(path(file))}>
                  {file.name}
                </LinkButton>
              ) : (
                file.name
              )}
              {strange[file.kind] && <span className="second-line font-sans">{strange[file.kind]}</span>}
            </span>
          ),
        },
        {
          title: 'Size',
          width: 90,
          stack: 'fact',
          align: 'right',
          cell: (file) => {
            const size = sizeOf(file)
            return size !== undefined && <span className="whitespace-nowrap">{bytes(size)}</span>
          },
        },
        { title: 'Changed', width: 170, stack: 'fact', cell: (file) => changedText(file) && <span className="text-bone-2 whitespace-nowrap">{changedText(file)}</span> },
        {
          title: '',
          width: 60,
          keep: true,
          cell: (file) => (
            <Actions
              of={file.name}
              more={
                <>
                  {free && <Button word="Move" onClick={() => move([file.name])} />}
                  <Button word="Download" onClick={() => download([file.name])} />
                  {free && (
                    <>
                      <Button word="Rename" onClick={() => rename(file.name)} />
                      <Button word="Remove" onClick={() => remove([file.name])} />
                    </>
                  )}
                </>
              }
            />
          ),
        },
      ]}
    />
  )
}

/** The time matters only today. */
const changedText = ({ changeTime }: FileEntry) => changeTime && (dayInText(changeTime) === 'today' ? when(changeTime) : dayInText(changeTime))

const icons: Partial<Record<FileKind, IconName>> = { [FileKind.FOLDER]: 'folder', [FileKind.LINK]: 'out' }

/** What to say about what is no file, because Nodekeep does not open it. */
const strange: Partial<Record<FileKind, string>> = { [FileKind.LINK]: 'A link to somewhere else', [FileKind.OTHER]: 'Not a usual file' }

/** Takes files that somebody drops anywhere on it. */
function DropZone({ onDrop, children }: { onDrop?: (files: ChosenFile[]) => void; children: ReactNode }) {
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
