// The litecom client core: a framework-free implementation of protocol/README.md's delivery
// rules for browsers (and the Capacitor app). Vue components read its state and subscribe to
// changes; nothing here depends on Vue.
import { create, fromBinary, fromJsonString, toBinary, toJsonString, type MessageInitShape } from '@bufbuild/protobuf'
import type { Event } from '../gen/litecom/v1/events_pb'
import {
  ClientFrameSchema,
  SendSchema,
  ServerFrameSchema,
  type Send,
  type ServerFrame,
} from '../gen/litecom/v1/frames_pb'
import { ErrorCode, type CommandInfo, type Ephemeral, type Pin, type SearchHit, type ThreadSummary } from '../gen/litecom/v1/frames_pb'
import { Presence, type Membership, type User } from '../gen/litecom/v1/types_pb'
import { fold, type MessageView } from './fold'
import { memoryStorage, type KeyValue } from './storage'

export const CLOSE_UNAUTHENTICATED = 4001
const PAGE = 50
const REQUEST_TIMEOUT_MS = 15_000

export type Status = 'connecting' | 'syncing' | 'ready' | 'offline' | 'signedOut'

export class ServerError extends Error {
  constructor(
    readonly code: ErrorCode,
    message: string,
  ) {
    super(message)
  }
}

export interface ClientOptions {
  // WebSocket endpoint, for example wss://chat.example.com/v1/ws.
  url: string
  token: string
  storage?: KeyValue
  // For tests and non-browser runtimes.
  WebSocket?: typeof WebSocket
  reconnectMinMs?: number
  reconnectMaxMs?: number
}

// Per-channel state. A loaded channel holds a contiguous window of events [low..high]; an
// unloaded one only tracks counts until it is opened.
export interface ChannelState {
  membership: Membership
  loaded: boolean
  events: Event[]
  hasOlder: boolean
  filling: boolean
  held: Event[]
  version: number
  cache?: { version: number; messages: MessageView[] }
}

interface PendingSend {
  id: string
  send: Send
  retryAt: number
  inflight?: number // request id of the current attempt
}

export interface FailedSend {
  id: string
  channelId: bigint
  error: ServerError
}

function lastSeq(ch: ChannelState): bigint {
  return ch.events.length ? ch.events[ch.events.length - 1].seq : 0n
}

export function newClientMsgId(): string {
  const b = new Uint8Array(16)
  crypto.getRandomValues(b)
  return Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
}

export class LitecomClient {
  status: Status = 'connecting'
  user?: User
  readonly channels = new Map<bigint, ChannelState>()
  readonly users = new Map<bigint, User>()
  readonly presence = new Map<bigint, Presence>()
  readonly failed: FailedSend[] = []
  // Command replies shown only to this user, per channel; never stored on the server.
  readonly ephemeral = new Map<bigint, Ephemeral[]>()
  commands: CommandInfo[] = []
  // Followed threads with replies, refreshed after replies arrive; see refreshThreads.
  threadSummaries: ThreadSummary[] = []
  private threadsTimer?: ReturnType<typeof setTimeout>
  // Who is typing where: "channel/threadRoot" -> user id -> when it lapses (ms).
  private typingState = new Map<string, Map<bigint, number>>()
  private typingTimer?: ReturnType<typeof setInterval>
  private lastTypingSent = new Map<string, number>()
  private threads = new Map<string, { channelId: bigint; rootSeq: bigint; events: Event[]; version: number; cache?: { version: number; messages: MessageView[] } }>()

  private ws?: WebSocket
  private nextId = 0
  private helloId = 0
  private cursor = 0n
  private outbox: PendingSend[] = []
  // Acked sends whose own event has not reached this client yet. The server acks before it
  // pushes the event, so without these a sent message would briefly vanish from the view.
  private awaitingEvent = new Map<string, { send: Send; channelId: bigint; seq: bigint }>()
  private waiting = new Map<number, { resolve: (f: ServerFrame) => void; reject: (e: Error) => void }>()
  private listeners = new Set<() => void>()
  private eventListeners = new Set<(ev: Event) => void>()
  private notifyScheduled = false
  private backoff: number
  private reconnectTimer?: ReturnType<typeof setTimeout>
  private retryTimer?: ReturnType<typeof setTimeout>
  private stopped = false
  private readonly storage: KeyValue
  private readonly WS: typeof WebSocket

  constructor(private readonly opts: ClientOptions) {
    this.storage = opts.storage ?? memoryStorage()
    this.WS = opts.WebSocket ?? globalThis.WebSocket
    this.backoff = opts.reconnectMinMs ?? 250
  }

  // subscribe registers a listener called (batched per microtask) after any state change.
  subscribe(fn: () => void): () => void {
    this.listeners.add(fn)
    return () => this.listeners.delete(fn)
  }

  // onEvent registers a callback for each new event as it arrives live (not history loads),
  // for notifications.
  onEvent(fn: (ev: Event) => void): () => void {
    this.eventListeners.add(fn)
    return () => this.eventListeners.delete(fn)
  }

  private changed() {
    if (this.notifyScheduled) return
    this.notifyScheduled = true
    queueMicrotask(() => {
      this.notifyScheduled = false
      for (const fn of this.listeners) fn()
    })
  }

  start() {
    this.stopped = false
    this.connect()
  }

  stop() {
    this.stopped = true
    clearTimeout(this.threadsTimer)
    clearInterval(this.typingTimer)
    this.typingTimer = undefined
    clearTimeout(this.reconnectTimer)
    clearTimeout(this.retryTimer)
    const ws = this.ws
    this.ws = undefined
    ws?.close(1000)
    this.disconnected()
    if (this.status !== 'signedOut') this.status = 'offline'
    this.changed()
  }

  // dropConnection closes the socket as a network failure would; the client reconnects.
  dropConnection() {
    this.ws?.close(4000, 'dropped')
  }

  private connect() {
    this.status = 'connecting'
    this.changed()
    const ws = new this.WS(this.opts.url, ['litecom.v1.proto'])
    ws.binaryType = 'arraybuffer'
    this.ws = ws
    ws.onopen = () => {
      this.helloId = ++this.nextId
      this.write(ws, {
        requestId: BigInt(this.helloId),
        kind: {
          case: 'hello',
          value: {
            sessionToken: this.opts.token,
            resumeAfterPos: this.cursor,
            skipReplay: this.cursor === 0n,
            clientName: 'litecom-web',
          },
        },
      })
    }
    ws.onmessage = (e) => {
      if (this.ws !== ws) return
      const frame = fromBinary(ServerFrameSchema, new Uint8Array(e.data as ArrayBuffer))
      this.receive(frame)
      this.changed()
    }
    ws.onclose = (e) => {
      if (this.ws !== ws) return
      this.disconnected()
      if (e.code === CLOSE_UNAUTHENTICATED) {
        this.status = 'signedOut'
        this.stopped = true
      } else if (!this.stopped) {
        this.status = 'offline'
        const max = this.opts.reconnectMaxMs ?? 10_000
        const wait = this.backoff / 2 + Math.random() * this.backoff
        this.backoff = Math.min(this.backoff * 2, max)
        this.reconnectTimer = setTimeout(() => this.connect(), wait)
      }
      this.changed()
    }
  }

  private write(ws: WebSocket, init: MessageInitShape<typeof ClientFrameSchema>) {
    if (ws.readyState !== ws.OPEN) return false
    ws.send(toBinary(ClientFrameSchema, create(ClientFrameSchema, init)))
    return true
  }

  // disconnected fails outstanding requests and forgets in-flight attempts; unacked sends stay
  // queued for the next connection.
  private disconnected() {
    for (const w of this.waiting.values()) w.reject(new Error('disconnected'))
    this.waiting.clear()
    for (const p of this.outbox) p.inflight = undefined
    for (const ch of this.channels.values()) {
      ch.filling = false
      ch.held = []
    }
    // A resume or reload replaces the windows; acked messages arrive with them.
    this.awaitingEvent.clear()
  }

  private receive(f: ServerFrame) {
    const id = Number(f.requestId)
    const k = f.kind
    switch (k.case) {
      case 'welcome':
        this.welcome(k.value)
        return
      case 'eventBatch':
        if (id === this.helloId) {
          for (const ev of k.value.events) this.apply(ev)
          if (!k.value.more) this.replayDone()
          return
        }
        break
      case 'event':
        if (k.value.event) this.apply(k.value.event)
        return
      case 'membership':
        this.upsertMembership(k.value)
        break
      case 'membershipRemoved':
        this.channels.delete(k.value.channelId)
        break
      case 'readMarker': {
        const ch = this.channels.get(k.value.channelId)
        if (ch && k.value.seq >= ch.membership.readSeq) {
          ch.membership.readSeq = k.value.seq
          ch.membership.mentionCount = k.value.mentionCount
        }
        break
      }
      case 'presenceChanged':
        this.presence.set(k.value.userId, k.value.presence)
        break
      case 'typingChanged': {
        const key = `${k.value.channelId}/${k.value.threadRootSeq}`
        const users = this.typingState.get(key) ?? new Map<bigint, number>()
        users.set(k.value.userId, Date.now() + 5000)
        this.typingState.set(key, users)
        this.typingTimer ??= setInterval(() => this.pruneTyping(), 1000)
        break
      }
      case 'userUpdated':
        if (k.value.user) this.users.set(k.value.user.id, k.value.user)
        break
      case 'sendAck':
        this.acked(k.value.clientMsgId, k.value.channelId, k.value.seq)
        break
      case 'error':
        if (this.sendFailed(id, k.value.code, k.value.message)) return
        break
    }
    const w = this.waiting.get(id)
    if (w && id !== 0) {
      this.waiting.delete(id)
      if (k.case === 'error') w.reject(new ServerError(k.value.code, k.value.message))
      else w.resolve(f)
    }
  }

  private welcome(w: Extract<ServerFrame['kind'], { case: 'welcome' }>['value']) {
    this.user = w.user
    if (w.user) this.users.set(w.user.id, w.user)
    this.status = 'syncing'
    this.backoff = this.opts.reconnectMinMs ?? 250
    const keep = new Set<bigint>()
    for (const m of w.memberships) {
      keep.add(m.channel!.id)
      this.upsertMembership(m)
    }
    for (const id of this.channels.keys()) if (!keep.has(id)) this.channels.delete(id)
    this.presence.clear()
    for (const p of w.presence) this.presence.set(p.userId, p.presence)
    if (w.resumeTruncated) {
      for (const ch of this.channels.values()) this.unload(ch)
      this.cursor = w.headPos
    }
    this.loadOutbox()
  }

  private upsertMembership(m: Membership) {
    const ch = this.channels.get(m.channel!.id)
    if (ch) {
      ch.membership = m
      ch.version++
    } else {
      this.channels.set(m.channel!.id, { membership: m, loaded: false, events: [], hasOlder: true, filling: false, held: [], version: 0 })
    }
  }

  private unload(ch: ChannelState) {
    ch.loaded = false
    ch.events = []
    ch.hasOlder = true
    ch.version++
  }

  private replayDone() {
    this.status = 'ready'
    for (const [id, ch] of this.channels) {
      if (ch.loaded && !ch.filling && lastSeq(ch) < ch.membership.channel!.lastSeq) this.fill(id, ch)
    }
    this.refreshThreadsSoon()
    void this.request({ case: 'listUsers', value: {} })
      .then((f) => {
        if (f.kind.case !== 'userList') return
        for (const u of f.kind.value.users) this.users.set(u.id, u)
        for (const p of f.kind.value.presence) this.presence.set(p.userId, p.presence)
        this.changed()
      })
      .catch(() => {})
    this.flush()
  }

  // apply adds one event: counts for any channel, and the event itself for a loaded channel,
  // keeping its window contiguous.
  private apply(ev: Event) {
    const ch = this.channels.get(ev.channelId)
    if (!ch) return
    this.applyToThreads(ev)
    // A message from someone ends their typing indicator there.
    if (ev.body.case === 'messagePosted') this.typingState.get(`${ev.channelId}/${ev.threadRootSeq}`)?.delete(ev.authorId)
    if (ev.threadRootSeq !== 0n && ev.body.case === 'messagePosted' && this.status === 'ready') this.refreshThreadsSoon()
    if (ev.pos > this.cursor) this.cursor = ev.pos
    const info = ch.membership.channel!
    if (ev.seq > info.lastSeq) {
      info.lastSeq = ev.seq
      if (this.mentionsMe(ev) && ev.seq > ch.membership.readSeq) ch.membership.mentionCount++
      if (this.status === 'ready') for (const fn of this.eventListeners) fn(ev)
    }
    if (!ch.loaded) return
    if (ch.filling) {
      ch.held.push(ev)
      return
    }
    const last = lastSeq(ch)
    if (ev.seq <= last) return
    if (ev.seq === last + 1n || (ch.events.length === 0 && !ch.hasOlder)) {
      ch.events.push(ev)
      ch.version++
      this.awaitingEvent.delete(ev.clientMsgId)
      return
    }
    ch.held.push(ev)
    this.fill(ev.channelId, ch)
  }

  mentionsMe(ev: Event): boolean {
    if (ev.body.case !== 'messagePosted' || !this.user || ev.authorId === this.user.id) return false
    const m = ev.body.value.mentions
    return !!m && (m.channel || m.userIds.includes(this.user.id) || (m.here && this.status === 'ready'))
  }

  private fill(channelId: bigint, ch: ChannelState) {
    ch.filling = true
    const ws = this.ws
    void this.request({ case: 'fetchEvents', value: { channelId, afterSeq: lastSeq(ch), limit: 500 } })
      .then((f) => {
        if (this.ws !== ws || this.channels.get(channelId) !== ch) return
        ch.filling = false
        const held = ch.held
        ch.held = []
        if (f.kind.case === 'eventBatch') {
          for (const ev of f.kind.value.events) this.apply(ev)
          if (f.kind.value.more && !ch.filling) this.fill(channelId, ch)
        }
        for (const ev of held) this.apply(ev)
        this.changed()
      })
      .catch(() => {
        // Disconnects reset filling; anything else retries shortly so held events are applied.
        if (this.ws === ws && this.channels.get(channelId) === ch && ch.filling) {
          setTimeout(() => {
            if (this.ws === ws && ch.filling) this.fill(channelId, ch)
          }, 500)
        }
      })
  }

  // loadLatest loads a channel's most recent page; call it when a channel is opened.
  async loadLatest(channelId: bigint): Promise<void> {
    const ch = this.channels.get(channelId)
    if (!ch || ch.loaded) return
    const f = await this.request({ case: 'fetchEvents', value: { channelId, backwards: true, limit: PAGE } })
    if (f.kind.case !== 'eventBatch' || this.channels.get(channelId) !== ch || ch.loaded) return
    ch.events = [...f.kind.value.events].reverse()
    ch.hasOlder = f.kind.value.more
    ch.loaded = true
    ch.version++
    if (lastSeq(ch) < ch.membership.channel!.lastSeq) this.fill(channelId, ch)
    this.changed()
  }

  // loadOlder prepends the page before the oldest loaded event; false when there is no more.
  async loadOlder(channelId: bigint): Promise<boolean> {
    const ch = this.channels.get(channelId)
    if (!ch?.loaded || !ch.hasOlder || ch.events.length === 0) return false
    const f = await this.request({ case: 'fetchEvents', value: { channelId, backwards: true, beforeSeq: ch.events[0].seq, limit: PAGE } })
    if (f.kind.case !== 'eventBatch') return false
    ch.events = [...[...f.kind.value.events].reverse(), ...ch.events]
    ch.hasOlder = f.kind.value.more
    ch.version++
    this.changed()
    return ch.hasOlder
  }

  // openThread loads a thread (its root, replies and their edits and reactions) and keeps it live
  // until closeThread.
  async openThread(channelId: bigint, rootSeq: bigint): Promise<void> {
    const key = `${channelId}/${rootSeq}`
    const f = await this.request({ case: 'fetchThread', value: { channelId, rootSeq } })
    if (f.kind.case !== 'eventBatch') return
    const existing = this.threads.get(key)
    const merged = new Map<bigint, Event>()
    for (const ev of [...(existing?.events ?? []), ...f.kind.value.events]) merged.set(ev.seq, ev)
    const events = [...merged.values()].sort((a, b) => (a.seq < b.seq ? -1 : 1))
    this.threads.set(key, { channelId, rootSeq, events, version: (existing?.version ?? 0) + 1 })
    this.changed()
  }

  closeThread(channelId: bigint, rootSeq: bigint) {
    this.threads.delete(`${channelId}/${rootSeq}`)
  }

  threadMessages(channelId: bigint, rootSeq: bigint): MessageView[] {
    const t = this.threads.get(`${channelId}/${rootSeq}`)
    if (!t) return []
    if (t.cache?.version !== t.version) t.cache = { version: t.version, messages: fold(t.events) }
    return t.cache.messages
  }

  private pruneTyping() {
    const now = Date.now()
    let any = false
    for (const [key, users] of this.typingState) {
      for (const [uid, until] of users) if (until <= now) users.delete(uid)
      if (users.size === 0) this.typingState.delete(key)
      else any = true
    }
    if (!any) {
      clearInterval(this.typingTimer)
      this.typingTimer = undefined
    }
    this.changed()
  }

  // typingUsers lists who is typing in a channel (thread root 0) or a thread.
  typingUsers(channelId: bigint, threadRootSeq = 0n): bigint[] {
    return [...(this.typingState.get(`${channelId}/${threadRootSeq}`)?.keys() ?? [])]
  }

  // typing reports that the user is typing, at most every 3 seconds per place.
  typing(channelId: bigint, threadRootSeq = 0n) {
    const key = `${channelId}/${threadRootSeq}`
    const now = Date.now()
    if (now - (this.lastTypingSent.get(key) ?? 0) < 3000) return
    this.lastTypingSent.set(key, now)
    void this.request({ case: 'setTyping', value: { channelId, threadRootSeq } }).catch(() => {})
  }

  private applyToThreads(ev: Event) {
    for (const t of this.threads.values()) {
      if (t.channelId !== ev.channelId) continue
      const body = ev.body
      const target = 'value' in body && body.value && 'targetSeq' in body.value ? body.value.targetSeq : 0n
      if (ev.threadRootSeq !== t.rootSeq && target !== t.rootSeq) continue
      if (t.events.length && ev.seq <= t.events[t.events.length - 1].seq) continue
      t.events.push(ev)
      t.version++
    }
  }

  // runCommand runs a slash command. Ephemeral replies are kept in ephemeral for display.
  async runCommand(channelId: bigint, text: string, threadRootSeq = 0n): Promise<void> {
    const f = await this.request({ case: 'runCommand', value: { channelId, threadRootSeq, text, clientMsgId: newClientMsgId() } })
    if (f.kind.case === 'ephemeral') {
      this.ephemeral.set(channelId, [...(this.ephemeral.get(channelId) ?? []), f.kind.value])
      this.changed()
    }
  }

  async loadCommands(): Promise<CommandInfo[]> {
    const f = await this.request({ case: 'listCommands', value: {} })
    if (f.kind.case === 'commandList') this.commands = f.kind.value.commands
    this.changed()
    return this.commands
  }

  // refreshThreadsSoon reloads followed threads after a short pause, coalescing bursts of replies.
  refreshThreadsSoon() {
    clearTimeout(this.threadsTimer)
    this.threadsTimer = setTimeout(() => {
      void this.request({ case: 'listThreads', value: {} })
        .then((f) => {
          if (f.kind.case === 'threadList') this.threadSummaries = f.kind.value.threads
          this.changed()
        })
        .catch(() => {})
    }, 300)
  }

  unreadThreads(): number {
    return this.threadSummaries.filter((t) => t.unreadCount > 0n).length
  }

  isFollowing(channelId: bigint, rootSeq: bigint): boolean {
    return this.threadSummaries.some((t) => t.channelId === channelId && t.root?.seq === rootSeq)
  }

  async markThreadRead(channelId: bigint, rootSeq: bigint, seq: bigint) {
    const t = this.threadSummaries.find((x) => x.channelId === channelId && x.root?.seq === rootSeq)
    if (t && t.unreadCount === 0n) return
    await this.request({ case: 'markThreadRead', value: { channelId, rootSeq, seq } }).catch(() => {})
    this.refreshThreadsSoon()
  }

  async setThreadFollow(channelId: bigint, rootSeq: bigint, follow: boolean) {
    await this.request({ case: 'setThreadFollow', value: { channelId, rootSeq, follow } })
    this.refreshThreadsSoon()
  }

  async listPins(channelId: bigint): Promise<Pin[]> {
    const f = await this.request({ case: 'listPins', value: { channelId } })
    return f.kind.case === 'pinList' ? f.kind.value.pins : []
  }

  pin(channelId: bigint, targetSeq: bigint, on: boolean): string {
    return on
      ? this.send({ channelId, body: { case: 'messagePinned', value: { targetSeq } } })
      : this.send({ channelId, body: { case: 'messageUnpinned', value: { targetSeq } } })
  }

  // search returns matching messages from the user's channels, newest first.
  async search(query: string): Promise<SearchHit[]> {
    const f = await this.request({ case: 'search', value: { query } })
    return f.kind.case === 'searchResults' ? f.kind.value.hits : []
  }

  // loadUntil loads a channel's history back to (at least) seq, for jumping to a message.
  async loadUntil(channelId: bigint, seq: bigint): Promise<void> {
    await this.loadLatest(channelId)
    for (let i = 0; i < 200; i++) {
      const ch = this.channels.get(channelId)
      if (!ch?.loaded || !ch.hasOlder || (ch.events.length && ch.events[0].seq <= seq)) return
      await this.loadOlder(channelId)
    }
  }

  messages(channelId: bigint): MessageView[] {
    const ch = this.channels.get(channelId)
    if (!ch) return []
    if (ch.cache?.version !== ch.version) ch.cache = { version: ch.version, messages: fold(ch.events) }
    return ch.cache.messages
  }

  // pending returns the queued sends for a channel, for showing messages as "sending".
  pending(channelId: bigint): Send[] {
    const awaiting = [...this.awaitingEvent.values()].filter((a) => a.channelId === channelId).map((a) => a.send)
    return [...awaiting, ...this.outbox.filter((p) => p.send.channelId === channelId).map((p) => p.send)]
  }

  // unacked counts sends the server has not acknowledged yet, across all channels.
  unacked(): number {
    return this.outbox.length
  }

  // send queues a send; it is delivered exactly once across reconnects and reloads, unless the
  // server rejects it (see failed).
  send(init: MessageInitShape<typeof SendSchema>): string {
    const id = newClientMsgId()
    const send = create(SendSchema, init)
    send.clientMsgId = id
    this.outbox.push({ id, send, retryAt: 0 })
    this.saveOutbox()
    this.flush()
    this.changed()
    return id
  }

  post(channelId: bigint, text: string, threadRootSeq = 0n, alsoInChannel = false, fileIds: string[] = []): string {
    return this.send({ channelId, threadRootSeq, body: { case: 'messagePosted', value: { text, alsoInChannel, files: fileIds.map((id) => ({ id })) } } })
  }

  edit(channelId: bigint, targetSeq: bigint, text: string): string {
    return this.send({ channelId, body: { case: 'messageEdited', value: { targetSeq, text } } })
  }

  remove(channelId: bigint, targetSeq: bigint): string {
    return this.send({ channelId, body: { case: 'messageDeleted', value: { targetSeq } } })
  }

  react(channelId: bigint, targetSeq: bigint, emoji: string, add: boolean): string {
    return add
      ? this.send({ channelId, body: { case: 'reactionAdded', value: { targetSeq, emoji } } })
      : this.send({ channelId, body: { case: 'reactionRemoved', value: { targetSeq, emoji } } })
  }

  markRead(channelId: bigint) {
    const ch = this.channels.get(channelId)
    const seq = ch?.membership.channel?.lastSeq ?? 0n
    if (!ch || seq <= ch.membership.readSeq) return
    ch.membership.readSeq = seq
    ch.membership.mentionCount = 0n
    void this.request({ case: 'markRead', value: { channelId, seq } }).catch(() => {})
    this.changed()
  }

  // request sends a frame and resolves with its reply; it rejects with ServerError or on
  // disconnect, and callers retry if they need to.
  request(kind: MessageInitShape<typeof ClientFrameSchema>['kind']): Promise<ServerFrame> {
    const ws = this.ws
    if (!ws || ws.readyState !== ws.OPEN) return Promise.reject(new Error('not connected'))
    const id = ++this.nextId
    return new Promise<ServerFrame>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.waiting.delete(id)
        reject(new Error('request timed out'))
      }, REQUEST_TIMEOUT_MS)
      this.waiting.set(id, {
        resolve: (f) => (clearTimeout(timer), resolve(f)),
        reject: (e) => (clearTimeout(timer), reject(e)),
      })
      this.write(ws, { requestId: BigInt(id), kind })
    })
  }

  // flush sends queued sends that have no attempt on this connection, in order, never past one
  // waiting to retry, so messages stay in the order written.
  private flush() {
    const ws = this.ws
    if (this.status !== 'ready' || !ws) return
    const now = Date.now()
    for (const p of this.outbox) {
      if (p.inflight !== undefined) continue
      if (p.retryAt > now) {
        clearTimeout(this.retryTimer)
        this.retryTimer = setTimeout(() => this.flush(), p.retryAt - now)
        break
      }
      p.inflight = ++this.nextId
      if (!this.write(ws, { requestId: BigInt(p.inflight), kind: { case: 'send', value: p.send } })) {
        p.inflight = undefined
        break
      }
    }
  }

  private acked(clientMsgId: string, channelId: bigint, seq: bigint) {
    const i = this.outbox.findIndex((p) => p.id === clientMsgId)
    if (i < 0) return
    const [p] = this.outbox.splice(i, 1)
    this.saveOutbox()
    const ch = this.channels.get(channelId)
    if (ch?.loaded && seq > lastSeq(ch)) this.awaitingEvent.set(clientMsgId, { send: p.send, channelId, seq })
  }

  // sendFailed handles an Error answering a send: retryable errors wait and retry, others drop
  // the send and record it for the UI. It returns false when the error was not for a send.
  private sendFailed(requestId: number, code: ErrorCode, message: string): boolean {
    const i = this.outbox.findIndex((p) => p.inflight === requestId)
    if (i < 0) return false
    const p = this.outbox[i]
    p.inflight = undefined
    if (code === ErrorCode.RATE_LIMITED || code === ErrorCode.UNAVAILABLE) {
      p.retryAt = Date.now() + 500 + Math.random() * 500
      this.flush()
      return true
    }
    this.outbox.splice(i, 1)
    this.saveOutbox()
    this.failed.push({ id: p.id, channelId: p.send.channelId, error: new ServerError(code, message) })
    return true
  }

  private outboxKey() {
    return this.user ? `litecom.outbox.${this.user.id}` : undefined
  }

  private saveOutbox() {
    const key = this.outboxKey()
    if (!key) return
    if (this.outbox.length === 0) this.storage.remove(key)
    else this.storage.set(key, JSON.stringify(this.outbox.map((p) => toJsonString(SendSchema, p.send))))
  }

  // loadOutbox merges sends saved by an earlier page load (or queued before Welcome) into the
  // queue, oldest first.
  private loadOutbox() {
    const key = this.outboxKey()
    const raw = key && this.storage.get(key)
    if (raw) {
      const queued = new Set(this.outbox.map((p) => p.id))
      const saved = (JSON.parse(raw) as string[]).map((s) => fromJsonString(SendSchema, s))
      const restored = saved.filter((s) => !queued.has(s.clientMsgId)).map((send) => ({ id: send.clientMsgId, send, retryAt: 0 }))
      this.outbox = [...restored, ...this.outbox]
    }
    this.saveOutbox()
  }
}
