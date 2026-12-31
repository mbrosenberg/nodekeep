import { Code, ConnectError } from '@connectrpc/connect'
import { beforeEach, expect, test, vi } from 'vitest'

// The browser is not there.
vi.hoisted(() => Object.assign(globalThis, { window: new EventTarget() }))

const { doneOf, sizeOf, Uploads } = await import('./uploads')
type Client = ConstructorParameters<typeof Uploads>[0]

const pieceBytes = 4
const folder = { folder: '/srv/archive' }

/** A node that keeps files in memory, and does what the real one does. */
class Node {
  drafts = new Map<string, Uint8Array>()
  there = new Map<string, string>()
  calls: string[] = []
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
    startUpload: async ({ name, replace }: { name: string; replace: boolean }) => {
      this.call(`start ${name}${replace ? ' to replace' : ''}`)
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
      const { there, drafts } = this
      return (async function* () {
        yield { checkedBytes: 0n, name: '' }
        const parts = []
        for (let start = 0; start < draft.length; start += pieceBytes) parts.push(...new Uint8Array(await crypto.subtle.digest('SHA-256', draft.slice(start, start + pieceBytes))))
        if (Buffer.compare(Buffer.from(await crypto.subtle.digest('SHA-256', new Uint8Array(parts))), hash) !== 0) throw new ConnectError('not the same', Code.FailedPrecondition)
        drafts.delete(id)
        there.set(id, new TextDecoder().decode(draft))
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
