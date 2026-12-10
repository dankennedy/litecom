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
    typing: vi.fn(),
    loadCommands: vi.fn(async () => []),
    ...extra,
  } as unknown as LitecomClient
}

function message(over: Partial<MessageView> = {}): MessageView {
  return {
    kind: 'message', seq: 5n, authorId: 2n, createdAt: Date.now(), clientMsgId: 'x', text: 'hello', action: false, senderName: '',
    attachments: [], files: [], threadRootSeq: 0n, alsoInChannel: false, edited: false, deleted: false, expired: false, pinned: false, reactions: new Map(), replyCount: 0, lastReplyAt: 0, ...over,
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
  type EditorHandle = { editor: import('@tiptap/core').Editor }
  const setup = (threadRootSeq?: bigint) => {
    const client = fakeClient()
    const w = mount(Composer, { props: { client, channelId: 7n, threadRootSeq, placeholder: 'msg', token: 't' }, attachTo: document.body })
    const editor = (w.findComponent({ name: 'RichEditor' }).vm as unknown as EditorHandle).editor
    const press = (key: string, init: KeyboardEventInit = {}) => editor.view.dom.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init }))
    return { client, w, editor, press }
  }

  it('sends formatted text as Markdown on Enter', async () => {
    const { client, w, editor, press } = setup()
    editor.commands.setContent({ type: 'doc', content: [{ type: 'paragraph', content: [{ type: 'text', text: 'ship ' }, { type: 'text', text: 'it', marks: [{ type: 'bold' }] }, { type: 'text', text: ' 2*3' }] }] })
    press('Enter')
    expect(client.post).toHaveBeenCalledWith(7n, 'ship **it** 2\\*3', 0n, false, [])
    expect(editor.isEmpty).toBe(true)
    w.unmount()
  })

  it('keeps Enter for new list items and sends with Ctrl+Enter', async () => {
    const { client, w, editor, press } = setup(4n)
    editor.commands.setContent({ type: 'doc', content: [{ type: 'bulletList', content: [{ type: 'listItem', content: [{ type: 'paragraph', content: [{ type: 'text', text: 'one' }] }] }] }] })
    editor.commands.setTextSelection(6) // end of "one", inside the list item
    press('Enter')
    expect(client.post).not.toHaveBeenCalled()
    expect(editor.getJSON().content?.[0].content).toHaveLength(2) // a new, empty item
    press('Enter', { ctrlKey: true })
    expect(client.post).toHaveBeenCalledWith(7n, '- one', 4n, false, []) // the new, empty item is not sent
    w.unmount()
  })

  it('runs slash commands as typed', async () => {
    const { client, w, editor, press } = setup(3n)
    editor.commands.setContent({ type: 'doc', content: [{ type: 'paragraph', content: [{ type: 'text', text: '/giphy cat_dog' }] }] })
    press('Enter')
    await flushPromises()
    expect(client.runCommand).toHaveBeenCalledWith(7n, '/giphy cat_dog', 3n)
    expect(client.post).not.toHaveBeenCalled()
    w.unmount()
  })

  it('formats the selection from the toolbar', async () => {
    const { client, w, editor } = setup()
    editor.commands.setContent({ type: 'doc', content: [{ type: 'paragraph', content: [{ type: 'text', text: 'loud' }] }] })
    editor.commands.selectAll()
    await w.find('button.bold').trigger('click')
    await w.find('button.send').trigger('click')
    expect(client.post).toHaveBeenCalledWith(7n, '**loud**', 0n, false, [])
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
