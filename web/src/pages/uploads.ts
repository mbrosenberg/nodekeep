import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { Code, ConnectError } from '@connectrpc/connect'
import { useSyncExternalStore } from 'react'
import { isSignedOut, messageOf, queries, uploading } from '../api'
import { holdPage } from '../newer'
import type { Upload } from '../gen/nodekeep/v1/file_pb'
import { bytes } from '../ui/format'
import { type At, toPath } from './file-path'

/** A file of the browser, with the folders in front of its name if it comes with them. */
export interface Chosen {
  name: string
  file: File
  /** It is a folder with nothing in it, and the file only stands for it. */
  emptyFolder?: boolean
}

/** Files that somebody adds in one step. The history has them as one entry. */
export interface Batch {
  id: string
  at: At
  /** What the user calls the folder. */
  title: string
  files: Chosen[]
  /**
   * asking: some names exist already, and nobody has said yet what to do. sending: the file arrives.
   * waiting: it goes on by itself, for example once there is a connection. checking: the node reads the file from
   * its disk again. stopped: somebody has to do something.
   */
  state: 'asking' | 'sending' | 'waiting' | 'checking' | 'stopped'
  /** The names that exist already. */
  existing: string[]
  replace: boolean
  /** The file that is on its way, and how much of it is there. */
  current: number
  done: number
  /** Why it waits. */
  reason: string
  /** The files that did not make it, and why. */
  problems: { chosen: Chosen; text: string }[]
  /** How many bytes arrive in a second. */
  speed: number
}

type Client = Pick<typeof uploading, 'findFiles' | 'startUpload' | 'writeUpload' | 'finishUpload' | 'cancelUpload'>

/** How many names one request asks for. */
const namesAtOnce = 500
/** Over how many milliseconds the speed counts. */
const speedOver = 5000

export const sizeOf = (batch: Batch) => batch.files.reduce((total, { file }) => total + file.size, 0)

/** How much of all files is there. */
export const doneOf = (batch: Batch) => batch.files.slice(0, batch.current).reduce((total, { file }) => total + file.size, 0) + batch.done

const sha256 = async (data: BufferSource) => new Uint8Array(await crypto.subtle.digest('SHA-256', data))

/** The browser cannot read the file any more. */
class Unreadable extends Error {}

/** The connection is gone, or the node restarts. The same request works later. */
const passes = (error: unknown) => !(error instanceof Unreadable) && [Code.Unavailable, Code.Unknown, Code.Internal, Code.Aborted, Code.DeadlineExceeded].includes(ConnectError.from(error).code)

/** Sends files to the node, one after the other, also while the user is on another page. */
export class Uploads {
  private batches: Batch[] = []
  private readonly listeners = new Set<() => void>()
  /** Ends what a batch does right now. */
  private readonly aborts = new Map<string, AbortController>()
  /** The files of a batch of which the node has only a part, by the names that the node gives them. */
  private readonly unfinished = new Map<string, Set<string>>()
  private readonly client: Client
  private working = false

  constructor(client: Client) {
    this.client = client
  }

  readonly subscribe = (listener: () => void) => {
    this.listeners.add(listener)
    return () => void this.listeners.delete(listener)
  }

  readonly list = () => this.batches

  private set(batches: Batch[]) {
    this.batches = batches
    this.listeners.forEach((listener) => listener())
  }

  private change(id: string, changed: Partial<Batch>) {
    this.set(this.batches.map((batch) => (batch.id === id ? { ...batch, ...changed } : batch)))
  }

  private find = (id: string) => this.batches.find((batch) => batch.id === id)

  /** Begins to add files to a folder. If some of the names exist there, it asks first. */
  async add(at: At, title: string, files: Chosen[]) {
    if (files.length === 0) return
    const existing: string[] = []
    const wanted = files.filter(({ emptyFolder }) => !emptyFolder).map(({ name }) => name)
    for (let start = 0; start < wanted.length; start += namesAtOnce) {
      const { names } = await this.client.findFiles({ folder: toPath(at), names: wanted.slice(start, start + namesAtOnce) })
      existing.push(...names)
    }
    const state = existing.length > 0 ? 'asking' : 'sending'
    this.set([...this.batches, { id: crypto.randomUUID(), at, title, files, state, existing, replace: false, current: 0, done: 0, reason: '', problems: [], speed: 0 }])
    void this.work()
  }

  /** Answers what to do with names that exist already. */
  answer(id: string, replace: boolean) {
    this.change(id, { state: 'sending', replace })
    void this.work()
  }

  /** Begins again with the files that did not make it, and those that come after them. */
  retry(id: string) {
    const batch = this.find(id)
    if (!batch) return
    this.change(id, { files: [...batch.problems.map(({ chosen }) => chosen), ...batch.files.slice(batch.current)], problems: [], current: 0, done: 0, state: 'sending' })
    void this.work()
  }

  /** Ends a batch. What has arrived completely stays. */
  cancel(id: string) {
    this.end(id)
    this.aborts.get(id)?.abort()
    this.unfinished.get(id)?.forEach((upload) => void this.forget(upload))
    this.unfinished.delete(id)
  }

  private end(id: string) {
    this.set(this.batches.filter((batch) => batch.id !== id))
  }

  /** Removes what has arrived. The node can still be busy with the last piece. */
  private async forget(id: string) {
    for (let attempt = 0; attempt < 5; attempt++) {
      try {
        await this.client.cancelUpload({ id })
        return
      } catch {
        await new Promise((done) => setTimeout(done, 500))
      }
    }
    // The page shows it as unfinished, and the node removes it after a day.
  }

  private async work() {
    if (this.working) return
    this.working = true
    holdPage('uploads', true)
    window.addEventListener('beforeunload', warn)
    for (let next = this.next(); next; next = this.next()) await this.send(next)
    window.removeEventListener('beforeunload', warn)
    holdPage('uploads', false)
    this.working = false
  }

  private next = () => this.batches.find(({ state }) => state === 'sending')

  /** Sends the files of a batch until all are there, or somebody has to do something. */
  private async send({ id }: Batch) {
    const abort = new AbortController()
    this.aborts.set(id, abort)
    for (let batch = this.find(id); batch && batch.current < batch.files.length; batch = this.find(id)) {
      const chosen = batch.files[batch.current]
      if (!chosen) break
      try {
        await this.sendFile(batch, chosen, abort.signal)
      } catch (error) {
        if (abort.signal.aborted) break
        const text = error instanceof Unreadable ? error.message : messageOf(error)
        const code = error instanceof Unreadable ? undefined : ConnectError.from(error).code
        this.change(id, { problems: [...(this.find(id)?.problems ?? []), { chosen, text }] })
        if (isSignedOut(error)) void queries.invalidateQueries({ queryKey: ['session'] })
        // The next file has the same problem.
        if (code === Code.ResourceExhausted || code === Code.Unauthenticated || code === Code.PermissionDenied) {
          this.change(id, { state: 'stopped', current: batch.current + 1, done: 0 })
          break
        }
      }
      this.change(id, { current: batch.current + 1, done: 0 })
    }
    this.aborts.delete(id)
    const ended = this.find(id)
    if (ended?.problems.length) this.change(id, { state: 'stopped' })
    else {
      this.end(id)
      this.unfinished.delete(id)
    }
  }

  private async sendFile(batch: Batch, chosen: Chosen, signal: AbortSignal) {
    // The hashes of the pieces stay for the next attempt, so that nobody reads them twice.
    const hashes: Uint8Array[] = []
    const unfinished = this.unfinished.get(batch.id) ?? new Set()
    this.unfinished.set(batch.id, unfinished)
    let upload = ''
    const began = (id: string) => {
      upload = id
      unfinished.add(id)
    }
    for (let wait = 1; ; wait = Math.min(wait * 2, 30)) {
      try {
        await this.attempt(batch, chosen, hashes, signal, began, () => (wait = 1))
        unfinished.delete(upload)
        return
      } catch (error) {
        signal.throwIfAborted()
        // The node has forgotten a part, for example after a power failure. It tells at the start what it has.
        const lost = ConnectError.from(error).code === Code.NotFound && upload !== ''
        if (!lost && !passes(error)) throw error
        if (lost) upload = ''
        this.change(batch.id, { state: 'waiting', reason: ConnectError.from(error).code === Code.Unavailable ? messageOf(error) : 'There is no connection.' })
      }
      await pause(wait * 1000, signal)
      signal.throwIfAborted()
    }
  }

  private async attempt(batch: Batch, { name, file, emptyFolder }: Chosen, hashes: Uint8Array[], signal: AbortSignal, began: (id: string) => void, moves: () => void) {
    const begun = await this.client.startUpload(
      { folder: toPath(batch.at), name, sizeBytes: BigInt(file.size), changeTime: timestampFromMs(file.lastModified), replace: batch.replace, group: batch.id, emptyFolder },
      { signal },
    )
    began(begun.id)
    const piece = begun.pieceBytes
    let sent = Number(begun.offset)
    const arrived = [{ at: performance.now(), sent }]
    this.change(batch.id, { state: 'sending', done: sent, speed: 0 })
    for (let index = 0, start = 0; start < file.size; index++, start += piece) {
      const missing = start >= sent
      if (!missing && hashes[index]) continue
      const content = await file
        .slice(start, start + piece)
        .arrayBuffer()
        .catch(() => {
          throw new Unreadable('It has changed on this computer, or is gone. Choose it again.')
        })
      hashes[index] ??= await sha256(content)
      signal.throwIfAborted()
      if (!missing) continue
      const { offset } = await this.client.writeUpload({ id: begun.id, offset: BigInt(start), content: new Uint8Array(content) }, { signal })
      if (Number(offset) !== start + content.byteLength) throw new ConnectError('The node has another part of the file.', Code.Unavailable)
      moves()
      sent = Number(offset)
      const now = performance.now()
      arrived.push({ at: now, sent })
      while (arrived[1] && now - arrived[1].at > speedOver) arrived.shift()
      const first = arrived[0]
      this.change(batch.id, { done: sent, speed: first ? ((sent - first.sent) / Math.max(1, now - first.at)) * 1000 : 0 })
    }
    this.change(batch.id, { state: 'checking' })
    const hash = await sha256(await new Blob(hashes as Uint8Array<ArrayBuffer>[]).arrayBuffer())
    const last = batch.current === batch.files.length - 1
    // The node tells how far it is, so that nobody on the way ends the request.
    for await (const { name } of this.client.finishUpload({ id: begun.id, hash, last }, { signal })) if (name) return
    throw new ConnectError('The answer is not complete.', Code.Unavailable)
  }
}

/** Finds the file of which the node has a part already, among those that somebody has chosen. */
export function sameFile({ name, sizeBytes }: Pick<Upload, 'name' | 'sizeBytes'>, files: Chosen[]): Chosen[] {
  if (files.length === 0) return []
  const base = name.slice(name.lastIndexOf('/') + 1)
  const same = files.find(({ file }) => file.name === base && BigInt(file.size) === sizeBytes)
  if (!same) throw new ConnectError(`This is another file. Choose ${base} with ${bytes(sizeBytes)}.`, Code.InvalidArgument)
  return [{ name, file: same.file }]
}

const warn = (event: BeforeUnloadEvent) => event.preventDefault()

/** Waits, but not longer than until there is a connection again. */
const pause = (milliseconds: number, signal: AbortSignal) =>
  new Promise<void>((done) => {
    const ended = new AbortController()
    const end = () => {
      clearTimeout(timer)
      ended.abort()
      done()
    }
    const timer = setTimeout(end, milliseconds)
    window.addEventListener('online', end, ended)
    signal.addEventListener('abort', end, ended)
  })

/** The files that this page adds. */
export const uploads = new Uploads(uploading)

export const useUploads = () => useSyncExternalStore(uploads.subscribe, uploads.list)
