<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { ServerError, type LitecomClient } from '../core/client'
import { strings } from '../strings'
import { state } from './store'

const props = defineProps<{ client: LitecomClient; channelId: bigint; threadRootSeq?: bigint; placeholder: string }>()
const emit = defineEmits<{ editLast: [] }>()

const text = ref('')
const error = ref('')
const input = ref<HTMLTextAreaElement>()
const selected = ref(0)
const caret = ref(0)

// Autocomplete: "@prefix" before the caret suggests people, "/prefix" at the start commands.
const suggestions = computed(() => {
  void state.tick
  const before = text.value.slice(0, caret.value)
  const cmd = /^\/([a-z0-9_-]*)$/.exec(before)
  if (cmd) {
    return props.client.commands
      .filter((c) => c.name.startsWith(cmd[1]))
      .slice(0, 8)
      .map((c) => ({ insert: `/${c.name} `, label: c.usage, hint: c.description, start: 0 }))
  }
  const at = /(^|\s)@([a-zA-Z0-9._-]*)$/.exec(before)
  if (at) {
    const q = at[2].toLowerCase()
    const start = before.length - at[2].length - 1
    const people = [...props.client.users.values()]
      .filter((u) => u.username.startsWith(q) || u.displayName.toLowerCase().startsWith(q))
      .slice(0, 6)
      .map((u) => ({ insert: `@${u.username} `, label: `@${u.username}`, hint: u.displayName, start }))
    const groups = ['here', 'channel']
      .filter((g) => g.startsWith(q))
      .map((g) => ({ insert: `@${g} `, label: `@${g}`, hint: '', start }))
    return [...people, ...groups]
  }
  return []
})

function track(e?: Event) {
  // Arrow keys move through suggestions; only other keys and clicks reset the choice.
  if (e instanceof KeyboardEvent && ['ArrowUp', 'ArrowDown', 'Tab', 'Enter'].includes(e.key)) return
  caret.value = input.value?.selectionStart ?? text.value.length
  selected.value = 0
  if (text.value.startsWith('/') && props.client.commands.length === 0) void props.client.loadCommands().catch(() => {})
}

async function choose(i: number) {
  const s = suggestions.value[i]
  if (!s) return
  text.value = text.value.slice(0, s.start) + s.insert + text.value.slice(caret.value)
  await nextTick()
  const pos = s.start + s.insert.length
  input.value?.setSelectionRange(pos, pos)
  caret.value = pos
  input.value?.focus()
}

async function submit() {
  const value = text.value.trim()
  if (!value) return
  error.value = ''
  if (/^\/[a-z0-9_-]+(\s|$)/i.test(value)) {
    try {
      await props.client.runCommand(props.channelId, value, props.threadRootSeq ?? 0n)
      text.value = ''
    } catch (e) {
      error.value = strings.commandFailed(e instanceof ServerError ? e.message : String(e))
    }
    return
  }
  props.client.post(props.channelId, value, props.threadRootSeq ?? 0n)
  text.value = ''
  caret.value = 0
}

function onKey(e: KeyboardEvent) {
  if (suggestions.value.length) {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      const n = suggestions.value.length
      selected.value = (selected.value + (e.key === 'ArrowDown' ? 1 : n - 1)) % n
      return
    }
    if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) {
      e.preventDefault()
      void choose(selected.value)
      return
    }
  }
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
    e.preventDefault()
    void submit()
  } else if (e.key === 'ArrowUp' && text.value === '') {
    e.preventDefault()
    emit('editLast')
  }
}

defineExpose({ focus: () => input.value?.focus() })
</script>

<template>
  <form class="composer" @submit.prevent="submit">
    <ul v-if="suggestions.length" class="suggestions" role="listbox">
      <li v-for="(s, i) in suggestions" :key="s.label" role="option" :aria-selected="i === selected" :class="{ active: i === selected }" @mousedown.prevent="choose(i)">
        <strong>{{ s.label }}</strong> <span class="muted">{{ s.hint }}</span>
      </li>
    </ul>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <textarea
      ref="input"
      v-model="text"
      rows="1"
      :placeholder="placeholder"
      :aria-label="placeholder"
      @keydown="onKey"
      @input="track"
      @click="track"
      @keyup="track"
    />
  </form>
</template>
