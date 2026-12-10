<script setup lang="ts">
import { Extension } from '@tiptap/core'
import Mention from '@tiptap/extension-mention'
import Placeholder from '@tiptap/extension-placeholder'
import { PluginKey } from '@tiptap/pm/state'
import StarterKit from '@tiptap/starter-kit'
import Suggestion, { type SuggestionOptions, type SuggestionProps } from '@tiptap/suggestion'
import { EditorContent, useEditor } from '@tiptap/vue-3'
import { onBeforeUnmount, ref } from 'vue'
import type { LitecomClient } from '../../core/client'
import { strings } from '../../strings'
import { fromMarkdown, toMarkdown } from './convert'

// A format-as-you-type message editor. It reads and writes the protocol's Markdown subset
// (convert.ts), so messages stay plain Markdown on the wire.
const props = withDefaults(
  defineProps<{ client: LitecomClient; placeholder: string; initial?: string; mode?: 'compose' | 'edit'; allowEmpty?: boolean }>(),
  { initial: '', mode: 'compose', allowEmpty: false },
)
const emit = defineEmits<{ submit: [markdown: string, plain: string]; cancel: []; editLast: []; typing: []; files: [files: File[]] }>()

interface Item {
  id: string
  label: string
  hint: string
}
// The open suggestion menu, if any. Key handling below defers to it while it is open.
const menu = ref<{ items: Item[]; index: number; pick: (item: Item) => void } | null>(null)

function suggestionRender(): ReturnType<NonNullable<SuggestionOptions<Item>['render']>> {
  const show = (p: SuggestionProps<Item>) => {
    menu.value = p.items.length ? { items: p.items, index: Math.min(menu.value?.index ?? 0, p.items.length - 1), pick: (item) => p.command(item) } : null
  }
  return {
    onStart: show,
    onUpdate: show,
    onExit: () => (menu.value = null),
    onKeyDown: ({ event }) => {
      const m = menu.value
      if (!m) return false
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        m.index = (m.index + (event.key === 'ArrowDown' ? 1 : m.items.length - 1)) % m.items.length
        return true
      }
      if (event.key === 'Enter' || event.key === 'Tab') {
        m.pick(m.items[m.index])
        return true
      }
      if (event.key === 'Escape') {
        menu.value = null
        return true
      }
      return false
    },
  }
}

const mentionItems = ({ query }: { query: string }): Item[] => {
  const q = query.toLowerCase()
  const people = [...props.client.users.values()]
    .filter((u) => u.username.startsWith(q) || u.displayName.toLowerCase().startsWith(q))
    .slice(0, 6)
    .map((u) => ({ id: u.username, label: `@${u.username}`, hint: u.displayName }))
  const groups = ['here', 'channel'].filter((g) => g.startsWith(q)).map((g) => ({ id: g, label: `@${g}`, hint: '' }))
  return [...people, ...groups]
}

const commandItems = ({ query }: { query: string }): Item[] => {
  if (props.client.commands.length === 0) void props.client.loadCommands().catch(() => {})
  return props.client.commands
    .filter((c) => c.name.startsWith(query.toLowerCase()))
    .slice(0, 8)
    .map((c) => ({ id: c.name, label: c.usage, hint: c.description }))
}

// "/" at the start of the message suggests slash commands.
const SlashCommands = Extension.create({
  name: 'slashCommands',
  addProseMirrorPlugins() {
    return [
      Suggestion<Item>({
        editor: this.editor,
        pluginKey: new PluginKey('slashCommands'),
        char: '/',
        startOfLine: true,
        items: commandItems,
        command: ({ editor, range, props: item }) => editor.chain().focus().insertContentAt(range, `/${item.id} `).run(),
        render: suggestionRender,
      }),
    ]
  },
})

function takeFiles(list?: FileList | null): boolean {
  if (!list?.length || props.mode !== 'compose') return false
  emit('files', [...list])
  return true
}

const picker = ref<HTMLInputElement>()
function picked(e: globalThis.Event) {
  const input = e.target as HTMLInputElement
  takeFiles(input.files)
  input.value = ''
}

function submit(): boolean {
  const e = editor.value
  if (!e) return false
  const markdown = toMarkdown(e.getJSON())
  const plain = e.getText({ blockSeparator: '\n' }).trim()
  if (!markdown && !plain && !props.allowEmpty) return true
  emit('submit', markdown, plain)
  if (props.mode === 'compose') e.commands.clearContent(true)
  return true
}

// Enter sends, except in a code block (new line) or a list (new item, as in Slack); an open
// suggestion menu takes Enter first. Ctrl/Cmd+Enter always sends.
const Keys = Extension.create({
  name: 'litecomKeys',
  priority: 1000,
  addKeyboardShortcuts() {
    return {
      Enter: () => {
        if (menu.value || this.editor.isActive('codeBlock') || this.editor.isActive('listItem')) return false
        return submit()
      },
      'Mod-Enter': () => submit(),
      ArrowUp: () => {
        if (menu.value || !this.editor.isEmpty || props.mode !== 'compose') return false
        emit('editLast')
        return true
      },
      Escape: () => {
        if (menu.value || props.mode !== 'edit') return false
        emit('cancel')
        return true
      },
    }
  },
})

const editor = useEditor({
  content: props.initial ? fromMarkdown(props.initial) : '',
  onUpdate: ({ editor: e }) => {
    if (!e.isEmpty && props.mode === 'compose') emit('typing')
  },
  autofocus: 'end',
  extensions: [
    StarterKit.configure({
      heading: false,
      underline: false,
      link: { openOnClick: false, autolink: true, defaultProtocol: 'https', protocols: ['http', 'https', 'mailto'] },
    }),
    Placeholder.configure({ placeholder: () => props.placeholder }),
    Mention.configure({
      HTMLAttributes: { class: 'mention' },
      renderText: ({ node }) => `@${node.attrs.id}`,
      renderHTML: ({ node }) => ['span', { class: 'mention' }, `@${node.attrs.id}`],
      suggestion: { char: '@', items: mentionItems, render: suggestionRender },
    }),
    SlashCommands,
    Keys,
  ],
  editorProps: {
    attributes: { 'aria-label': props.placeholder, role: 'textbox', 'aria-multiline': 'true' },
    // Pasted or dropped files become attachments rather than editor content.
    handlePaste: (_view, event) => takeFiles(event.clipboardData?.files),
    handleDrop: (_view, event) => takeFiles((event as DragEvent).dataTransfer?.files),
  },
})
onBeforeUnmount(() => editor.value?.destroy())

type Mark = 'bold' | 'italic' | 'strike' | 'code'
const toolbar: { name: string; label: string; title: string; run: () => void; active?: () => boolean }[] = [
  { name: 'bold', label: 'B', title: 'Bold (Ctrl+B)', run: () => editor.value?.chain().focus().toggleBold().run(), active: () => !!editor.value?.isActive('bold') },
  { name: 'italic', label: 'I', title: 'Italic (Ctrl+I)', run: () => editor.value?.chain().focus().toggleItalic().run(), active: () => !!editor.value?.isActive('italic') },
  { name: 'strike', label: 'S', title: 'Strikethrough (Ctrl+Shift+S)', run: () => editor.value?.chain().focus().toggleStrike().run(), active: () => !!editor.value?.isActive('strike') },
  { name: 'link', label: '🔗', title: 'Link', run: () => toggleLinkInput(), active: () => !!editor.value?.isActive('link') },
  { name: 'bulletList', label: '•', title: 'Bulleted list', run: () => editor.value?.chain().focus().toggleBulletList().run(), active: () => !!editor.value?.isActive('bulletList') },
  { name: 'orderedList', label: '1.', title: 'Numbered list', run: () => editor.value?.chain().focus().toggleOrderedList().run(), active: () => !!editor.value?.isActive('orderedList') },
  { name: 'blockquote', label: '❝', title: 'Quote', run: () => editor.value?.chain().focus().toggleBlockquote().run(), active: () => !!editor.value?.isActive('blockquote') },
  { name: 'code', label: '</>', title: 'Code (Ctrl+E)', run: () => editor.value?.chain().focus().toggleCode().run(), active: () => !!editor.value?.isActive('code' as Mark) },
  { name: 'codeBlock', label: '{ }', title: 'Code block (Ctrl+Alt+C)', run: () => editor.value?.chain().focus().toggleCodeBlock().run(), active: () => !!editor.value?.isActive('codeBlock') },
  { name: 'divider', label: '―', title: 'Divider', run: () => editor.value?.chain().focus().setHorizontalRule().run() },
]

const linkOpen = ref(false)
const linkURL = ref('')
function toggleLinkInput() {
  if (editor.value?.isActive('link')) {
    editor.value.chain().focus().unsetLink().run()
    return
  }
  linkURL.value = ''
  linkOpen.value = !linkOpen.value
}
function applyLink() {
  const url = linkURL.value.trim()
  if (url) {
    const href = /^[a-z]+:/i.test(url) ? url : `https://${url}`
    const e = editor.value!
    if (e.state.selection.empty) e.chain().focus().insertContent({ type: 'text', text: url, marks: [{ type: 'link', attrs: { href } }] }).run()
    else e.chain().focus().setLink({ href }).run()
  }
  linkOpen.value = false
}

const emojiOpen = ref(false)
const emoji = ['😀', '😂', '😊', '😍', '🤔', '😅', '😭', '😎', '👍', '👎', '👏', '🙏', '💪', '👀', '🎉', '🔥', '❤️', '✅', '❌', '⚠️', '🚀', '💯', '☕', '🍕']
function insertEmoji(e: string) {
  editor.value?.chain().focus().insertContent(e).run()
  emojiOpen.value = false
}

defineExpose({ focus: () => editor.value?.commands.focus('end'), editor })
</script>

<template>
  <div class="rich-editor" :class="mode">
    <ul v-if="menu" class="suggestions" role="listbox">
      <li v-for="(item, i) in menu.items" :key="item.id" role="option" :aria-selected="i === menu.index" :class="{ active: i === menu.index }" @mousedown.prevent="menu.pick(item)">
        <strong>{{ item.label }}</strong> <span class="muted">{{ item.hint }}</span>
      </li>
    </ul>
    <EditorContent :editor="editor" class="editor-body" />
    <div class="toolbar" role="toolbar" :aria-label="strings.formatting">
      <button
        v-for="b in toolbar"
        :key="b.name"
        type="button"
        class="icon"
        :class="[b.name, { on: b.active?.() }]"
        :title="b.title"
        :aria-label="b.title"
        :aria-pressed="b.active ? b.active() : undefined"
        @mousedown.prevent
        @click="b.run()"
      >
        {{ b.label }}
      </button>
      <button type="button" class="icon" :title="strings.emoji" :aria-label="strings.emoji" @mousedown.prevent @click="emojiOpen = !emojiOpen">☺</button>
      <template v-if="mode === 'compose'">
        <button type="button" class="icon attach" :title="strings.attachFile" :aria-label="strings.attachFile" @mousedown.prevent @click="picker?.click()">📎</button>
        <input ref="picker" type="file" multiple hidden @change="picked" />
      </template>
      <span class="spacer"></span>
      <template v-if="mode === 'edit'">
        <span class="muted small">{{ strings.editHint }}</span>
        <button type="button" @click="emit('cancel')">{{ strings.cancel }}</button>
        <button type="button" class="primary" @click="submit">{{ strings.save }}</button>
      </template>
      <button v-else type="button" class="primary send" :title="strings.send" :aria-label="strings.send" @click="submit">➤</button>
    </div>
    <form v-if="linkOpen" class="link-input" @submit.prevent="applyLink">
      <input v-model="linkURL" type="text" :placeholder="strings.linkURL" autofocus @keydown.esc="linkOpen = false" />
      <button type="submit">{{ strings.addLink }}</button>
    </form>
    <div v-if="emojiOpen" class="emoji-grid">
      <button v-for="e in emoji" :key="e" type="button" class="icon" @mousedown.prevent @click="insertEmoji(e)">{{ e }}</button>
    </div>
  </div>
</template>
