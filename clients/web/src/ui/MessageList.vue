<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import type { LitecomClient } from '../core/client'
import type { MessageView } from '../core/fold'
import { strings } from '../strings'
import MessageItem from './MessageItem.vue'

const props = defineProps<{
  client: LitecomClient
  channelId: bigint
  token: string
  messages: MessageView[]
  pending: MessageView[]
  hasOlder: boolean
  inThread?: boolean
  editing: bigint | null
}>()
const emit = defineEmits<{ thread: [seq: bigint]; edit: [seq: bigint | null]; older: [] }>()

const scroller = ref<HTMLElement>()
let stick = true

// Consecutive messages by the same author within five minutes are grouped under one header.
const rows = computed(() => {
  const all = [...props.messages.filter((m) => props.inThread || m.threadRootSeq === 0n || m.alsoInChannel), ...props.pending]
  return all.map((m, i) => {
    const prev = all[i - 1]
    const grouped = !!prev && prev.kind === 'message' && m.kind === 'message' && prev.authorId === m.authorId && !prev.senderName && !m.senderName && m.createdAt - prev.createdAt < 5 * 60_000
    return { m, grouped, pending: i >= all.length - props.pending.length }
  })
})

function onScroll() {
  const el = scroller.value
  if (!el) return
  stick = el.scrollHeight - el.scrollTop - el.clientHeight < 40
  if (el.scrollTop < 80 && props.hasOlder) emit('older')
}

// Stay at the bottom as messages arrive while the reader is there; when older messages are
// prepended, keep what they were looking at in place.
watch(
  () => [rows.value.length, rows.value[0]?.m.seq],
  async ([, first], [, oldFirst]) => {
    const el = scroller.value
    if (!el) return
    const fromBottom = el.scrollHeight - el.scrollTop
    await nextTick()
    if (first !== oldFirst && !stick) el.scrollTop = el.scrollHeight - fromBottom
    else if (stick) el.scrollTop = el.scrollHeight
  },
)
onMounted(() => {
  if (scroller.value) scroller.value.scrollTop = scroller.value.scrollHeight
})
</script>

<template>
  <div ref="scroller" class="list" @scroll="onScroll">
    <p v-if="hasOlder" class="muted center">{{ strings.loadOlder }}</p>
    <p v-else-if="!inThread" class="muted center">{{ strings.beginning }}</p>
    <MessageItem
      v-for="r in rows"
      :key="r.pending ? `p-${r.m.clientMsgId}` : String(r.m.seq)"
      :client="client"
      :channel-id="channelId"
      :msg="r.m"
      :token="token"
      :grouped="r.grouped"
      :pending="r.pending"
      :in-thread="inThread"
      :editing="!r.pending && editing === r.m.seq"
      @thread="emit('thread', $event)"
      @edit="emit('edit', $event)"
    />
    <slot />
  </div>
</template>
