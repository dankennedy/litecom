<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { LitecomClient } from '../core/client'
import type { Event } from '../gen/litecom/v1/events_pb'
import type { Pin } from '../gen/litecom/v1/frames_pb'
import { strings } from '../strings'
import Markdown from './Markdown.vue'
import { displayName, state } from './store'

// The right-hand panel for a channel's pinned messages or the user's followed threads.
const props = defineProps<{ client: LitecomClient; kind: 'pins' | 'threads'; channelId?: bigint }>()
const emit = defineEmits<{ close: []; jump: [channelId: bigint, seq: bigint]; thread: [channelId: bigint, rootSeq: bigint] }>()

const pins = ref<Pin[]>([])
watch(
  () => [props.kind, props.channelId, props.kind === 'pins' ? state.tick : 0] as const,
  async () => {
    if (props.kind === 'pins' && props.channelId !== undefined) pins.value = await props.client.listPins(props.channelId).catch(() => [])
  },
  { immediate: true },
)
if (props.kind === 'threads') props.client.refreshThreadsSoon()

const channelName = (id: bigint) => `#${props.client.channels.get(id)?.membership.channel?.name || '…'}`
const when = (ms: bigint) => new Date(Number(ms)).toLocaleString()
const rows = computed(() => {
  void state.tick
  if (props.kind === 'pins') {
    return pins.value.map((p) => ({ key: `p${p.message!.seq}`, ev: p.message as Event, channelId: props.channelId!, unread: 0, meta: `${strings.pinned} · ${displayName(props.client, p.pinnedBy)}` }))
  }
  return props.client.threadSummaries.map((t) => ({
    key: `t${t.channelId}/${t.root!.seq}`,
    ev: t.root as Event,
    channelId: t.channelId,
    unread: Number(t.unreadCount),
    meta: `${channelName(t.channelId)} · ${strings.replies(Number(t.replyCount))} · ${when(t.lastReplyUnixMs)}`,
  }))
})

function open(r: (typeof rows.value)[number]) {
  if (props.kind === 'pins') emit('jump', r.channelId, r.ev.seq)
  else emit('thread', r.channelId, r.ev.seq)
}
</script>

<template>
  <aside class="pane thread list-pane">
    <header class="pane-header">
      <h1>{{ kind === 'pins' ? strings.pinnedMessages : strings.threads }}</h1>
      <button class="icon" :aria-label="strings.close" @click="emit('close')">✕</button>
    </header>
    <div class="list">
      <p v-if="!rows.length" class="muted center">{{ kind === 'pins' ? strings.noPins : strings.noThreads }}</p>
      <button v-for="r in rows" :key="r.key" class="hit" @click="open(r)">
        <span class="muted small">
          {{ displayName(client, r.ev.authorId) }} · {{ r.meta }}
          <strong v-if="r.unread" class="new">{{ strings.newReplies(r.unread) }}</strong>
        </span>
        <Markdown v-if="r.ev.body.case === 'messagePosted'" :text="r.ev.body.value.text" />
      </button>
    </div>
  </aside>
</template>
