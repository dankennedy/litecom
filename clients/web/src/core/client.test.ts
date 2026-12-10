// @vitest-environment node
import { afterEach, describe, expect, inject, it } from 'vitest'
import { ChannelKind } from '../gen/litecom/v1/types_pb'
import { LitecomClient } from './client'
import { memoryStorage, type KeyValue } from './storage'

const clients: LitecomClient[] = []
afterEach(() => {
  for (const c of clients.splice(0)) c.stop()
})

function connect(who: 'root' | 'bob', storage?: KeyValue, token = inject('tokens')[who]) {
  const c = new LitecomClient({ url: inject('wsURL'), token, storage, reconnectMinMs: 20, reconnectMaxMs: 100 })
  clients.push(c)
  c.start()
  return c
}

function until(c: LitecomClient, cond: () => boolean, what: string, ms = 8000): Promise<void> {
  return new Promise((ok, fail) => {
    if (cond()) return ok()
    const timer = setTimeout(() => (stop(), fail(new Error(`timed out waiting for ${what}`))), ms)
    const stop = c.subscribe(() => {
      if (cond()) {
        clearTimeout(timer)
        stop()
        ok()
      }
    })
  })
}

let channelNo = 0
async function sharedChannel(root: LitecomClient, bob: LitecomClient): Promise<bigint> {
  await until(root, () => root.status === 'ready', 'root ready')
  await until(bob, () => bob.status === 'ready', 'bob ready')
  const f = await root.request({ case: 'createChannel', value: { kind: ChannelKind.PUBLIC, name: `c${Date.now()}-${channelNo++}` } })
  const id = f.kind.case === 'membership' ? f.kind.value.channel!.id : 0n
  await bob.request({ case: 'joinChannel', value: { channelId: id } })
  await root.loadLatest(id)
  await bob.loadLatest(id)
  return id
}

const texts = (c: LitecomClient, ch: bigint) => c.messages(ch).filter((m) => m.kind === 'message').map((m) => m.text)

describe('LitecomClient against litecomd', () => {
  it('delivers messages between clients and clears the outbox on ack', async () => {
    const root = connect('root')
    const bob = connect('bob')
    const ch = await sharedChannel(root, bob)
    root.post(ch, 'hello bob')
    expect(root.pending(ch).map((s) => s.body.value)).toHaveLength(1)
    await until(bob, () => texts(bob, ch).includes('hello bob'), 'bob to receive')
    // The message stays shown as pending from send until its own event arrives: never neither.
    await until(root, () => {
      const shown = texts(root, ch).length + root.pending(ch).length
      expect(shown).toBe(1)
      return texts(root, ch).length === 1
    }, 'root to see its own message')
    expect(root.unacked()).toBe(0)
  })

  it('catches up after a dropped connection without duplicates', async () => {
    const root = connect('root')
    const bob = connect('bob')
    const ch = await sharedChannel(root, bob)
    bob.dropConnection()
    for (let i = 0; i < 3; i++) root.post(ch, `while away ${i}`)
    await until(root, () => root.unacked() === 0, 'acks')
    await until(bob, () => texts(bob, ch).length === 3, 'bob to catch up')
    expect(texts(bob, ch)).toEqual(['while away 0', 'while away 1', 'while away 2'])
  })

  it('keeps unsent messages across a reload', async () => {
    const storage = memoryStorage()
    const first = connect('root', storage)
    const bob = connect('bob')
    const ch = await sharedChannel(first, bob)
    // Queue while the socket is down, then "close the tab" before it reconnects.
    first.stop()
    first.post(ch, 'written offline')
    await until(first, () => first.status !== 'ready', 'offline')
    const second = connect('root', storage)
    await until(bob, () => texts(bob, ch).includes('written offline'), 'delivery after reload')
    await until(second, () => second.unacked() === 0, 'outbox drained')
  })

  it('pages history backwards', async () => {
    const root = connect('root')
    const bob = connect('bob')
    const ch = await sharedChannel(root, bob)
    for (let i = 0; i < 30; i++) root.post(ch, `r${i}`)
    for (let i = 0; i < 30; i++) bob.post(ch, `b${i}`)
    await until(root, () => root.unacked() === 0, 'root acks', 15_000)
    await until(bob, () => bob.unacked() === 0, 'bob acks', 15_000)

    const fresh = connect('root')
    await until(fresh, () => fresh.status === 'ready', 'fresh ready')
    await fresh.loadLatest(ch)
    expect(fresh.messages(ch)).toHaveLength(50)
    expect(await fresh.loadOlder(ch)).toBe(false)
    expect(texts(fresh, ch)).toHaveLength(60) // plus root's and bob's join lines
  }, 30_000)

  it('folds edits, reactions, replies and deletes', async () => {
    const root = connect('root')
    const bob = connect('bob')
    const ch = await sharedChannel(root, bob)
    root.post(ch, 'typo')
    await until(root, () => texts(root, ch).includes('typo'), 'post')
    const seq = root.messages(ch).find((m) => m.text === 'typo')!.seq
    root.edit(ch, seq, 'fixed')
    bob.react(ch, seq, ':+1:', true)
    bob.post(ch, 'a reply', seq)
    await until(bob, () => {
      const m = bob.messages(ch).find((x) => x.seq === seq)
      return !!m && m.edited && m.replyCount === 1 && (m.reactions.get(':+1:')?.length ?? 0) === 1
    }, 'folded state')
    root.remove(ch, seq)
    await until(bob, () => bob.messages(ch).find((x) => x.seq === seq)?.deleted === true, 'delete')
  })

  it('shows who is typing until their message arrives', async () => {
    const root = connect('root')
    const bob = connect('bob')
    const ch = await sharedChannel(root, bob)
    root.typing(ch)
    await until(bob, () => bob.typingUsers(ch).length === 1, 'typing indicator')
    root.post(ch, 'done typing')
    await until(bob, () => texts(bob, ch).includes('done typing') && bob.typingUsers(ch).length === 0, 'indicator cleared by the message')
  })

  it('attaches uploaded files to a message', async () => {
    const root = connect('root')
    const bob = connect('bob')
    const ch = await sharedChannel(root, bob)
    const res = await fetch(`${inject('httpURL')}/v1/files?name=notes.txt`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${inject('tokens').root}`, Accept: 'application/json' },
      body: 'meeting notes',
    })
    const { file } = (await res.json()) as { file: { id: string } }
    root.post(ch, '', 0n, false, [file.id])
    await until(bob, () => bob.messages(ch).some((m) => m.files[0]?.name === 'notes.txt'), 'the file message')
    const m = bob.messages(ch).find((x) => x.files.length)!
    expect(m.files[0].mimeType).toBe('text/plain; charset=utf-8')
    expect(m.files[0].size).toBe(13n)
  })

  it('searches messages and loads history back to a hit', async () => {
    const root = connect('root')
    const bob = connect('bob')
    const ch = await sharedChannel(root, bob)
    root.post(ch, 'the zebra crossing plan')
    for (let i = 0; i < 25; i++) bob.post(ch, `filler ${i}`)
    await until(bob, () => bob.unacked() === 0 && texts(bob, ch).length === 26, 'posts', 15_000)
    const hits = await bob.search('zebr')
    expect(hits).toHaveLength(1)
    const fresh = connect('bob')
    await until(fresh, () => fresh.status === 'ready', 'fresh ready')
    await fresh.loadUntil(ch, hits[0].seq)
    expect(fresh.messages(ch).some((m) => m.seq === hits[0].seq)).toBe(true)
  }, 30_000)

  it('tracks pins and unread replies in followed threads', async () => {
    const root = connect('root')
    const bob = connect('bob')
    const ch = await sharedChannel(root, bob)
    root.post(ch, 'needs a reviewer')
    await until(root, () => texts(root, ch).includes('needs a reviewer'), 'post')
    const seq = root.messages(ch).find((m) => m.text === 'needs a reviewer')!.seq
    bob.pin(ch, seq, true)
    await until(root, () => root.messages(ch).find((m) => m.seq === seq)?.pinned === true, 'pinned')
    expect((await root.listPins(ch)).map((p) => p.message?.seq)).toEqual([seq])
    bob.post(ch, 'on it', seq)
    await until(root, () => root.threadSummaries.some((t) => t.root?.seq === seq && t.unreadCount === 1n), 'an unread reply', 10_000)
    expect(root.unreadThreads()).toBeGreaterThanOrEqual(1)
  })

  it('signs out on an invalid session', async () => {
    const c = connect('root', undefined, 'not-a-token')
    await until(c, () => c.status === 'signedOut', 'signed out')
  })
})
