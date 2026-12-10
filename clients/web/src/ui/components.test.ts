import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { create } from '@bufbuild/protobuf'
import type { LitecomClient } from '../core/client'
import type { MessageView } from '../core/fold'
import { UserSchema, UserRole } from '../gen/litecom/v1/types_pb'
import AuthView from './AuthView.vue'
import Composer from './Composer.vue'
import Markdown from './Markdown.vue'
import MessageItem from './MessageItem.vue'

const me = create(UserSchema, { id: 1n, username: 'alice', displayName: 'Alice', role: UserRole.MEMBER })
const bob = create(UserSchema, { id: 2n, username: 'bob', displayName: 'Bob' })

function fakeClient(extra: Partial<LitecomClient> = {}) {
  return {
    user: me,
    users: new Map([[1n, me], [2n, bob]]),
    commands: [{ name: 'giphy', usage: '/giphy <search>', description: 'GIFs' }],
    post: vi.fn(),
    react: vi.fn(),
    edit: vi.fn(),
    remove: vi.fn(),
    runCommand: vi.fn(async () => {}),
    loadCommands: vi.fn(async () => []),
    ...extra,
  } as unknown as LitecomClient
}

function message(over: Partial<MessageView> = {}): MessageView {
  return {
    kind: 'message', seq: 5n, authorId: 2n, createdAt: Date.now(), clientMsgId: 'x', text: 'hello', action: false, senderName: '',
    attachments: [], threadRootSeq: 0n, edited: false, deleted: false, reactions: new Map(), replyCount: 0, lastReplyAt: 0, ...over,
  }
}

describe('Markdown', () => {
  it('renders markup as text and highlights mentions of the reader', () => {
    const w = mount(Markdown, { props: { text: '<b>x</b> **y** @alice @bob', me: 'alice' } })
    expect(w.find('b').exists()).toBe(false)
    expect(w.text()).toContain('<b>x</b>')
    expect(w.find('strong').text()).toBe('y')
    expect(w.findAll('.mention').map((m) => m.classes('self'))).toEqual([true, false])
  })
})

describe('Composer', () => {
  it('posts on Enter and keeps Shift+Enter for new lines', async () => {
    const client = fakeClient()
    const w = mount(Composer, { props: { client, channelId: 7n, placeholder: 'msg' } })
    const ta = w.find('textarea')
    await ta.setValue('first line')
    await ta.trigger('keydown', { key: 'Enter', shiftKey: true })
    expect(client.post).not.toHaveBeenCalled()
    await ta.trigger('keydown', { key: 'Enter' })
    expect(client.post).toHaveBeenCalledWith(7n, 'first line', 0n)
    expect((ta.element as HTMLTextAreaElement).value).toBe('')
  })

  it('runs slash commands instead of posting them', async () => {
    const client = fakeClient()
    const w = mount(Composer, { props: { client, channelId: 7n, threadRootSeq: 3n, placeholder: 'msg' } })
    await w.find('textarea').setValue('/giphy cats')
    await w.find('textarea').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(client.runCommand).toHaveBeenCalledWith(7n, '/giphy cats', 3n)
    expect(client.post).not.toHaveBeenCalled()
  })

  it('completes @mentions', async () => {
    const client = fakeClient()
    const w = mount(Composer, { props: { client, channelId: 7n, placeholder: 'msg' }, attachTo: document.body })
    const ta = w.find('textarea')
    await ta.setValue('hi @bo')
    ;(ta.element as HTMLTextAreaElement).setSelectionRange(6, 6)
    await ta.trigger('input')
    expect(w.findAll('.suggestions li').map((l) => l.text())).toContain('@bob Bob')
    await ta.trigger('keydown', { key: 'Tab' })
    expect((ta.element as HTMLTextAreaElement).value).toBe('hi @bob ')
    w.unmount()
  })
})

describe('MessageItem', () => {
  const props = (client: LitecomClient, msg: MessageView) => ({ client, channelId: 7n, msg, token: 't', grouped: false, editing: false })

  it('toggles a reaction off when the reader already reacted', async () => {
    const client = fakeClient()
    const w = mount(MessageItem, { props: props(client, message({ reactions: new Map([[':tada:', [1n, 2n]]]) })) })
    const btn = w.find('.reactions button')
    expect(btn.text()).toBe('🎉 2')
    expect(btn.classes()).toContain('mine')
    await btn.trigger('click')
    expect(client.react).toHaveBeenCalledWith(7n, 5n, ':tada:', false)
  })

  it('shows deleted messages as tombstones without actions', () => {
    const w = mount(MessageItem, { props: props(fakeClient(), message({ deleted: true, text: '' })) })
    expect(w.text()).toContain('This message was deleted.')
    expect(w.find('.actions').exists()).toBe(false)
  })

  it('offers edit only on the reader’s own messages', () => {
    expect(mount(MessageItem, { props: props(fakeClient(), message({ authorId: 1n })) }).find('[title="Edit"]').exists()).toBe(true)
    expect(mount(MessageItem, { props: props(fakeClient(), message({ authorId: 2n })) }).find('[title="Edit"]').exists()).toBe(false)
  })
})

describe('AuthView', () => {
  it('signs in and reports the session', async () => {
    const fetch = vi.fn(async () => new Response(JSON.stringify({ sessionToken: 'tok', user: { id: '1' } })))
    vi.stubGlobal('fetch', fetch)
    const w = mount(AuthView, { props: { mode: 'login', token: '' } })
    await w.find('input[autocomplete=username]').setValue('alice')
    await w.find('input[type=password]').setValue('long enough')
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(w.emitted('signedIn')?.[0]).toEqual([{ token: 'tok', userId: '1' }])
    vi.unstubAllGlobals()
  })

  it('refuses an invite link without a token', async () => {
    const w = mount(AuthView, { props: { mode: 'invite', token: '' } })
    await flushPromises()
    expect(w.find('[role=alert]').text()).toContain('incomplete')
  })
})
