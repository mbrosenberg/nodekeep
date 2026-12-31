import { Code, ConnectError } from '@connectrpc/connect'
import { beforeEach, expect, test, vi } from 'vitest'

// The browser is not there.
vi.hoisted(() => Object.assign(globalThis, { window: new EventTarget() }))

const { doneOf, sameFile, sizeOf, Uploads } = await import('./uploads')
const { readDropped } = await import('./dropped-files')
type Client = ConstructorParameters<typeof Uploads>[0]

const pieceBytes = 4
const folder = { folder: '/srv/archive' }

/** A node that keeps files in memory, and does what the real one does. */
class Node {
  drafts = new Map<string, Uint8Array>()
  there = new Map<string, string>()
  /** The files that have arrived, by their group and name. */
  arrived = new Set<string>()
  calls: string[] = []
  begun = new Map<string, { group: string; replace: boolean }>()
  /** Each one makes the file arrive, but not the answer. */
  lostAnswers: true[] = []
  /** Fails the next calls with a name, one after the other. */
  problems: [string, ConnectError][] = []

  private call(name: string) {
    this.calls.push(name)
    const at = this.problems.findIndex(([call]) => name.startsWith(call))
    const [problem] = at < 0 ? [] : this.problems.splice(at, 1)
    if (problem) throw problem[1]
  }

  client = {
    findFiles: async ({ names }: { names: string[] }) => ({ names: names.filter((name) => this.there.has(name)) }),
    startUpload: async ({ name, replace, group, sizeBytes, emptyFolder }: { name: string; replace: boolean; group: string; sizeBytes: bigint; emptyFolder?: boolean }) => {
      this.call(`start ${name}${replace ? ' to replace' : ''}${emptyFolder ? ' as a folder' : ''}`)
      this.begun.set(name, { group, replace })
      if (this.arrived.has(`${group} ${name}`)) return { id: name, offset: sizeBytes, pieceBytes }
      if (!this.drafts.has(name)) this.drafts.set(name, new Uint8Array())
      return { id: name, offset: BigInt(this.drafts.get(name)?.length ?? 0), pieceBytes }
    },
    writeUpload: async ({ id, offset, content }: { id: string; offset: bigint; content: Uint8Array }) => {
      this.call(`write ${id} ${offset}`)
      const draft = this.drafts.get(id)
      if (!draft) throw new ConnectError('gone', Code.NotFound)
      if (draft.length === Number(offset)) this.drafts.set(id, new Uint8Array([...draft, ...content]))
      return { offset: BigInt(this.drafts.get(id)?.length ?? 0) }
    },
    finishUpload: ({ id, hash, last }: { id: string; hash: Uint8Array; last: boolean }) => {
      this.call(`finish ${id}${last ? ' as the last one' : ''}`)
      const draft = this.drafts.get(id) ?? new Uint8Array()
      const { there, drafts, arrived } = this
      const lost = this.lostAnswers.splice(0, 1).length > 0
      const { group = '', replace = false } = this.begun.get(id) ?? {}
      const key = `${group} ${id}`
      return (async function* () {
        yield { checkedBytes: 0n, name: '' }
        if (arrived.has(key)) {
          yield { checkedBytes: 0n, name: id }
          return
        }
        const parts = []
        for (let start = 0; start < draft.length; start += pieceBytes) parts.push(...new Uint8Array(await crypto.subtle.digest('SHA-256', draft.slice(start, start + pieceBytes))))
        if (Buffer.compare(Buffer.from(await crypto.subtle.digest('SHA-256', new Uint8Array(parts))), hash) !== 0) throw new ConnectError('not the same', Code.FailedPrecondition)
        drafts.delete(id)
        there.set(there.has(id) && !replace ? `${id} (2)` : id, new TextDecoder().decode(draft))
        arrived.add(key)
        if (lost) throw new ConnectError('Failed to fetch', Code.Unknown)
        yield { checkedBytes: 0n, name: id }
      })()
    },
    cancelUpload: async ({ id }: { id: string }) => {
      this.call(`cancel ${id}`)
      this.drafts.delete(id)
      return {}
    },
  } as unknown as Client
}

let node: Node
let uploads: InstanceType<typeof Uploads>

beforeEach(() => {
  node = new Node()
  uploads = new Uploads(node.client)
})

const file = (name: string, content: string) => ({ name, file: new File([content], name, { lastModified: 0 }) })
const add = (...files: [string, string][]) => uploads.add(folder, 'Archive', files.map(([name, content]) => file(name, content)))
const ended = () => vi.waitFor(() => expect(uploads.list()).toEqual([]), 5000)
const state = (wanted: string) => vi.waitFor(() => expect(uploads.list()[0]?.state).toBe(wanted), 5000)

test('sends files piece by piece, one after the other', async () => {
  await add(['one.txt', '0123456789'], ['folder/two.txt', ''])
  await ended()
  expect(node.calls).toEqual(['start one.txt', 'write one.txt 0', 'write one.txt 4', 'write one.txt 8', 'finish one.txt', 'start folder/two.txt', 'finish folder/two.txt as the last one'])
  expect(Object.fromEntries(node.there)).toEqual({ 'one.txt': '0123456789', 'folder/two.txt': '' })
})

test('goes on with what is there', async () => {
  node.drafts.set('one.txt', new TextEncoder().encode('01234567'))
  await add(['one.txt', '0123456789'])
  await ended()
  expect(node.calls).toEqual(['start one.txt', 'write one.txt 8', 'finish one.txt as the last one'])
  expect(node.there.get('one.txt')).toBe('0123456789')
})

test('goes on by itself after a break', async () => {
  node.problems = [
    ['write one.txt 4', new ConnectError('Failed to fetch', Code.Unknown)],
    ['write one.txt 8', new ConnectError('gone', Code.NotFound)],
  ]
  await add(['one.txt', '0123456789'])
  await state('waiting')
  expect(uploads.list()[0]?.reason).toBe('There is no connection.')
  // The connection is there again before the time is over.
  window.dispatchEvent(new Event('online'))
  await ended()
  expect(node.there.get('one.txt')).toBe('0123456789')
})

test('does not add a file twice if the answer gets lost', async () => {
  node.lostAnswers = [true]
  await add(['one.txt', '0123456789'])
  await state('waiting')
  window.dispatchEvent(new Event('online'))
  await ended()
  expect(node.calls.slice(-2)).toEqual(['start one.txt', 'finish one.txt as the last one'])
  expect(Object.fromEntries(node.there)).toEqual({ 'one.txt': '0123456789' })
})

test('adds folders with nothing in them', async () => {
  const entry = (name: string, inside: unknown[]) => ({ name, isFile: false, createReader: () => ({ readEntries: (done: (entries: unknown[]) => void) => done(inside.splice(0)) }) })
  const film = { name: 'one.mkv', isFile: true, file: (done: (file: File) => void) => done(new File(['x'], 'one.mkv')) }
  const dropped = { webkitGetAsEntry: () => entry('films', [film, entry('later', [])]) }
  const files = await readDropped([dropped] as unknown as DataTransferItemList)
  expect(files.map(({ name, emptyFolder }) => [name, emptyFolder])).toEqual([['films/one.mkv', undefined], ['films/later', true]])
  // A folder that is there already is no reason to ask.
  node.there.set('films/later', '')
  await uploads.add(folder, 'Archive', files)
  await ended()
  expect(node.calls).toContain('start films/later as a folder')
})

test('goes on only with the same file', () => {
  const begun = { name: 'films/one.mkv', sizeBytes: 3n }
  const same = file('one.mkv', 'one')
  expect(sameFile(begun, [file('two.mkv', 'two'), same])).toEqual([{ name: 'films/one.mkv', file: same.file }])
  expect(sameFile(begun, [])).toEqual([])
  expect(() => sameFile(begun, [file('one.mkv', 'another')])).toThrow('This is another file. Choose one.mkv with 3 B.')
})

test('asks before it replaces something', async () => {
  node.there.set('one.txt', 'old')
  await add(['one.txt', 'new'], ['two.txt', 'new'])
  const [batch] = uploads.list()
  expect(batch).toMatchObject({ state: 'asking', existing: ['one.txt'] })
  expect(node.calls).toEqual([])
  uploads.answer(batch?.id ?? '', true)
  await ended()
  expect(node.calls).toContain('start one.txt to replace')
  expect(node.there.get('one.txt')).toBe('new')
})

test('leaves out what does not work, and tries it again', async () => {
  node.problems = [['start one.txt', new ConnectError('one.txt is a folder', Code.FailedPrecondition)]]
  await add(['one.txt', 'one'], ['two.txt', 'two'])
  await state('stopped')
  expect([...node.there.keys()]).toEqual(['two.txt'])
  const [batch] = uploads.list()
  expect(batch?.problems.map(({ chosen, text }) => `${chosen.name}: ${text}`)).toEqual(['one.txt: One.txt is a folder.'])
  uploads.retry(batch?.id ?? '')
  await ended()
  expect([...node.there.keys()]).toEqual(['two.txt', 'one.txt'])
})

test('stops when the disk is full', async () => {
  node.problems = [['write one.txt', new ConnectError('the disk is full', Code.ResourceExhausted)]]
  await add(['one.txt', 'one'], ['two.txt', 'two'])
  await state('stopped')
  expect(node.calls).toEqual(['start one.txt', 'write one.txt 0'])
  uploads.retry(uploads.list()[0]?.id ?? '')
  await ended()
  expect([...node.there.keys()]).toEqual(['one.txt', 'two.txt'])
  expect(node.calls.filter((call) => call.startsWith('cancel'))).toEqual([])
})

test('removes the part of a file also after the disk was full', async () => {
  node.problems = [['write one.txt 4', new ConnectError('the disk is full', Code.ResourceExhausted)]]
  await add(['one.txt', '0123456789'])
  await state('stopped')
  expect(node.drafts.size).toBe(1)
  uploads.cancel(uploads.list()[0]?.id ?? '')
  await vi.waitFor(() => expect(node.drafts.size).toBe(0))
})

test('removes what has arrived if somebody cancels', async () => {
  node.problems = [['write one.txt 4', new ConnectError('Failed to fetch', Code.Unknown)], ['cancel', new ConnectError('busy', Code.Unavailable)]]
  await add(['one.txt', '0123456789'], ['two.txt', 'two'])
  await state('waiting')
  const [batch] = uploads.list()
  if (!batch) throw new Error('It is gone')
  expect([doneOf(batch), sizeOf(batch)]).toEqual([4, 13])
  uploads.cancel(batch.id)
  await vi.waitFor(() => expect(node.calls.filter((call) => call === 'cancel one.txt')).toHaveLength(2), 5000)
  expect([uploads.list(), node.drafts.size, node.there.size]).toEqual([[], 0, 0])
})
