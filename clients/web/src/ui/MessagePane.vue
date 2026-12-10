<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import type { LitecomClient } from '../core/client'
import { ChannelKind, NotifyLevel, UserRole } from '../gen/litecom/v1/types_pb'
import { strings } from '../strings'
import Composer from './Composer.vue'
import Markdown from './Markdown.vue'
import MessageList from './MessageList.vue'
import { pendingViews } from './pending'
import { displayName, state } from './store'

const props = defineProps<{ client: LitecomClient; channelId: bigint; token: string; focusSeq?: bigint | null }>()
const emit = defineEmits<{ thread: [seq: bigint]; focused: []; pins: [] }>()

// Jumping to a message (from search): load history back to it, scroll to it and highlight it.
watch(
  () => props.focusSeq,
  async (seq) => {
    if (seq === null || seq === undefined) return
    await props.client.loadUntil(props.channelId, seq).catch(() => {})
    await nextTick()
    const el = document.getElementById(`msg-${props.channelId}-${seq}`)
    el?.scrollIntoView({ block: 'center' })
    el?.classList.add('highlight')
    setTimeout(() => el?.classList.remove('highlight'), 2000)
    emit('focused')
  },
  { immediate: true },
)

const editing = ref<bigint | null>(null)
const composer = ref<InstanceType<typeof Composer>>()

const ch = computed(() => {
  void state.tick
  return props.client.channels.get(props.channelId)
})
// The topic and retention note, as plain text for the tooltip when the line is cut short.
const subtitle = computed(() => {
  const info = ch.value?.membership.channel
  return [info?.topic, info?.retentionDays ? strings.keptFor(info.retentionDays) : ''].filter(Boolean).join(' · ')
})

const title = computed(() => {
  const info = ch.value?.membership.channel
  if (!info) return ''
  if (info.kind !== ChannelKind.DIRECT) return `#${info.name}`
  const me = props.client.user?.id
  const others = ch.value!.membership.memberIds.filter((id) => id !== me)
  return others.length ? others.map((id) => displayName(props.client, id)).join(', ') : strings.you
})
const messages = computed(() => {
  void state.tick
  return props.client.messages(props.channelId)
})
const pending = computed(() => {
  void state.tick
  return pendingViews(props.client.pending(props.channelId), props.client.user?.id ?? 0n, 0n)
})
const ephemeral = computed(() => {
  void state.tick
  return (props.client.ephemeral.get(props.channelId) ?? []).filter((e) => e.threadRootSeq === 0n)
})
const typing = computed(() => {
  void state.tick
  return props.client.typingUsers(props.channelId).map((id) => displayName(props.client, id))
})
const failed = computed(() => {
  void state.tick
  return props.client.failed.filter((f) => f.channelId === props.channelId)
})

watch(
  () => props.channelId,
  async () => {
    editing.value = null
    await nextTick()
    composer.value?.focus()
  },
  { immediate: true },
)

// Load the channel whenever it is open, connected and not loaded: on opening, after a page load
// (the channel is restored before the connection is up), and after a reset on reconnect.
watch(
  () => [props.channelId, state.tick] as const,
  ([id]) => {
    if (props.client.status === 'ready' && ch.value && !ch.value.loaded) void props.client.loadLatest(id).catch(() => {})
  },
  { immediate: true },
)

// Opening a channel, or new messages arriving while it is open and the window is focused,
// marks it read.
watch(
  () => [props.channelId, ch.value?.membership.channel?.lastSeq, state.tick],
  () => {
    if (document.visibilityState === 'visible' && document.hasFocus()) props.client.markRead(props.channelId)
  },
  { immediate: true },
)

let loadingOlder = false
async function older() {
  if (loadingOlder) return
  loadingOlder = true
  try {
    await props.client.loadOlder(props.channelId)
  } finally {
    loadingOlder = false
  }
}

function editLast() {
  const me = props.client.user?.id
  const last = [...messages.value].reverse().find((m) => m.kind === 'message' && m.authorId === me && !m.deleted && m.threadRootSeq === 0n)
  if (last) editing.value = last.seq
}

const isAdmin = computed(() => {
  void state.tick
  return props.client.user?.role === UserRole.ADMIN
})
function setRetention(e: globalThis.Event) {
  const days = Number((e.target as HTMLSelectElement).value)
  void props.client.request({ case: 'setRetention', value: { channelId: props.channelId, days } }).catch(() => {})
}

function setLevel(e: globalThis.Event) {
  const level = Number((e.target as HTMLSelectElement).value) as NotifyLevel
  void props.client.request({ case: 'setNotifyLevel', value: { channelId: props.channelId, level } }).catch(() => {})
}
</script>

<template>
  <section v-if="ch" class="pane">
    <!-- The channel's name, topic and controls sit in the top toolbar, around search. -->
    <Teleport defer to="#channel-title">
      <h1>{{ title }}</h1>
      <div v-if="subtitle" class="topic" :title="subtitle">
        <Markdown v-if="ch.membership.channel?.topic" :text="ch.membership.channel.topic" />
        <span v-if="ch.membership.channel?.retentionDays">{{ strings.keptFor(ch.membership.channel.retentionDays) }}</span>
      </div>
    </Teleport>
    <Teleport defer to="#channel-tools">
      <button :title="strings.pinnedMessages" @click="emit('pins')">📌 {{ strings.pinned }}</button>
      <select v-if="isAdmin && ch.membership.channel?.kind !== ChannelKind.DIRECT" :value="ch.membership.channel?.retentionDays ?? 0" :title="strings.keepFor" :aria-label="strings.keepFor" @change="setRetention">
        <option :value="0">{{ strings.keepFor }}: {{ strings.keepDefault }}</option>
        <option v-for="d in [30, 90, 365]" :key="d" :value="d">{{ strings.keepFor }}: {{ strings.keepDays(d) }}</option>
      </select>
      <select :value="ch.membership.notifyLevel || NotifyLevel.ALL" :title="strings.notifyLevel" :aria-label="strings.notifyLevel" @change="setLevel">
        <option :value="NotifyLevel.ALL">{{ strings.notifyAll }}</option>
        <option :value="NotifyLevel.MENTIONS">{{ strings.notifyMentions }}</option>
        <option :value="NotifyLevel.NONE">{{ strings.notifyNone }}</option>
      </select>
    </Teleport>
    <MessageList
      :client="client"
      :channel-id="channelId"
      :token="token"
      :messages="messages"
      :pending="pending"
      :has-older="!ch.loaded || ch.hasOlder"
      :editing="editing"
      @thread="emit('thread', $event)"
      @edit="editing = $event"
      @older="older"
    >
      <div v-for="(e, i) in ephemeral" :key="`e${i}`" class="ephemeral">
        <span class="muted small">{{ strings.onlyYou }}</span>
        <Markdown :text="e.text" />
        <div v-for="(a, j) in e.attachments" :key="j" class="attachment">
          <strong v-if="a.title">{{ a.title }}</strong>
          <Markdown v-if="a.text" :text="a.text" />
        </div>
      </div>
      <p v-for="f in failed" :key="f.id" class="error">{{ strings.failed(f.error.message) }}</p>
    </MessageList>
    <p class="typing muted small-print" aria-live="polite">{{ typing.length ? strings.typing(typing) : '' }}</p>
    <Composer ref="composer" :client="client" :channel-id="channelId" :token="token" :placeholder="strings.messagePlaceholder(title)" @edit-last="editLast" />
  </section>
  <section v-else class="pane empty">
    <p class="muted">{{ strings.noChannel }}</p>
  </section>
</template>
